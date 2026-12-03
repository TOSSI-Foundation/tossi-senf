// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package service implements the Nsenf_SensingService producer (TS 29.545
// v0.3.0): sensing service subscriptions, their authorization (TS 23.137
// 5.1.2), the processing of the sensing data and the notifications
// (TS 23.137 6.2).
package service

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/area"
	"github.com/TOSSI-Foundation/tossi-senf/internal/auth"
	"github.com/TOSSI-Foundation/tossi-senf/internal/fusion"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/jsonpatch"
	"github.com/TOSSI-Foundation/tossi-senf/internal/models"
	"github.com/TOSSI-Foundation/tossi-senf/internal/sbi"
	"github.com/TOSSI-Foundation/tossi-senf/internal/track"
)

// APIPrefix is the path of the Nsenf_SensingService API (TS 29.545 6.1.1).
const APIPrefix = "/nsenf-sensing/v1"

// Config holds the service settings.
type Config struct {
	APIRoot             string        // {apiRoot} in Location headers, e.g. http://senf:8000
	Auth                auth.Table    // AF authorization data
	Fusion              fusion.Params // docs/senf-math.md 4
	Track               track.Config  // docs/senf-math.md 5
	Confidence          float64       // of the reported shapes, 0..1
	MeasurementInterval time.Duration // sensing report period asked of the gNBs
	OneTimeRounds       int           // rounds before a one time report without objects
	Tick                time.Duration // housekeeping period
}

// DefaultConfig returns the defaults of docs/senf-math.md and the plan.
func DefaultConfig() Config {
	return Config{
		Fusion: fusion.DefaultParams, Track: track.DefaultConfig, Confidence: 0.68,
		MeasurementInterval: 1024 * time.Millisecond, OneTimeRounds: 5, Tick: 200 * time.Millisecond,
	}
}

// Service is the Nsenf_SensingService producer.
type Service struct {
	cfg    Config
	src    Source
	client *http.Client
	log    *slog.Logger
	now    func() time.Time

	mu   sync.Mutex
	subs map[string]*sub

	rmu    sync.Mutex
	rounds []EchoRound // the last rounds' echo points (rounds.go)
}

// StatusNumbers returns the service's numbers for the TossiCore status line: the sensing subscriptions it holds.
func (s *Service) StatusNumbers() []any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return []any{"subscriptions", len(s.subs)}
}

// New returns a service using src for the sensing entities and client for
// notifications.
func New(cfg Config, src Source, client *http.Client, log *slog.Logger) *Service {
	return &Service{cfg: cfg, src: src, client: client, log: log.With("part", "nsenf"), now: time.Now, subs: map[string]*sub{}}
}

// SetClock replaces the clock (tests and simulations); call before use.
func (s *Service) SetClock(now func() time.Time) { s.now = now }

// Handler returns the HTTP handler of the API.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+APIPrefix+"/subscriptions", s.create)
	mux.HandleFunc("PATCH "+APIPrefix+"/subscriptions/{subscriptionId}", s.modify)
	mux.HandleFunc("DELETE "+APIPrefix+"/subscriptions/{subscriptionId}", s.remove)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, APIPrefix+"/subscriptions") {
			w.Header().Set("Allow", "POST, PATCH, DELETE")
			sbi.WriteProblem(w, &sbi.Problem{Status: http.StatusMethodNotAllowed, Body: models.ProblemDetails{
				Status: http.StatusMethodNotAllowed, Title: "Method Not Allowed",
			}})
			return
		}
		sbi.WriteProblem(w, sbi.NewProblem(http.StatusNotFound, sbi.CauseInvalidAPI, "unknown resource "+r.URL.Path))
	})
	return mux
}

// Count returns the number of active subscriptions.
func (s *Service) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.subs)
}

// Shutdown ends every subscription telling its AF (a termination notification, TS 29.545 5.2.2.4.2), waiting at most
// d for the notifications to go: an AF that does not answer never holds the SenF's stop.
func (s *Service) Shutdown(d time.Duration) {
	s.mu.Lock()
	subs := make([]*sub, 0, len(s.subs))
	for _, x := range s.subs {
		subs = append(subs, x)
	}
	s.mu.Unlock()
	deadline := time.After(d)
	var replies []chan struct{}
	for _, x := range subs {
		r := make(chan struct{})
		select {
		case x.inbox <- shutdownMsg{r}:
			replies = append(replies, r)
		case <-x.done:
		case <-deadline:
			return
		}
	}
	for _, r := range replies {
		select {
		case <-r:
		case <-deadline:
			return
		}
	}
}

// Close ends all subscriptions (no notification: the SenF is stopping).
func (s *Service) Close() {
	s.mu.Lock()
	subs := make([]*sub, 0, len(s.subs))
	for _, x := range s.subs {
		subs = append(subs, x)
	}
	s.mu.Unlock()
	for _, x := range subs {
		x.stop()
	}
}

func (s *Service) forget(id string) {
	s.mu.Lock()
	delete(s.subs, id)
	s.mu.Unlock()
}

func (s *Service) get(id string) *sub {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.subs[id]
}

func (x *sub) stop() {
	reply := make(chan struct{})
	select {
	case x.inbox <- stopMsg{reply}:
		<-reply
	case <-x.done:
	}
}

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// prepare validates, authorizes and builds the areas of a subscription in
// frame (a zero frame is chosen from the target areas).
func (s *Service) prepare(m *models.SensingServiceSubscription, frame *geo.Frame) ([]area.Area, *sbi.Problem) {
	now := s.now()
	if p := validate(m, now); p != nil {
		return nil, p
	}
	geoAreas := make([]models.GeographicArea, len(m.SensReq.TargetSensingArea))
	for i, a := range m.SensReq.TargetSensingArea {
		geoAreas[i] = a.TargetArea
	}
	if frame.Origin == (geo.Geodetic{}) {
		o, err := area.Origin(geoAreas)
		if err != nil {
			return nil, sbi.NewProblem(http.StatusBadRequest, sbi.CauseMandatoryIEIncorrect, "target sensing area",
				models.InvalidParam{Param: "/sensReq/targetSensingArea"})
		}
		*frame = geo.NewFrame(o)
	}
	areas := make([]area.Area, len(geoAreas))
	for i, a := range m.SensReq.TargetSensingArea {
		ar, err := area.New(*frame, a.TargetArea, a.AltInfo, s.cfg.Auth.Undulation)
		if err != nil {
			p := fmt.Sprintf("/sensReq/targetSensingArea/%d/targetArea", i)
			return nil, sbi.NewProblem(http.StatusBadRequest, sbi.CauseMandatoryIEIncorrect, err.Error(),
				models.InvalidParam{Param: p, Reason: err.Error()})
		}
		areas[i] = ar
	}
	if rej := s.cfg.Auth.Check(auth.Request{
		AfID: m.AfID, Type: m.SensReq.SensingType, Areas: m.SensReq.TargetSensingArea,
		Window: m.SensRepParams.TimeWindow, Frame: *frame, Now: now,
	}); rej != nil {
		return nil, &sbi.Problem{Status: http.StatusForbidden, Body: models.ProblemDetailsSensingService{
			ProblemDetails: models.ProblemDetails{Status: http.StatusForbidden, Title: "Forbidden", Cause: string(rej.Cause), Detail: rej.Detail},
			SuggSensInfo:   rej.Suggestion,
		}}
	}
	if err := s.src.Available(*frame, areas); err != nil {
		if errors.Is(err, ErrNoSenE) {
			return nil, sbi.NewProblem(http.StatusServiceUnavailable, string(models.CauseNoAvailableSenE), err.Error())
		}
		return nil, sbi.NewProblem(http.StatusInternalServerError, sbi.CauseSystemFailure, err.Error())
	}
	return areas, nil
}

// create handles Nsenf_SensingService_Subscribe, creation (TS 29.545
// 5.2.2.2.2).
func (s *Service) create(w http.ResponseWriter, r *http.Request) {
	var m models.SensingServiceSubscription
	if p := sbi.ReadJSON(r, sbi.ContentJSON, &m); p != nil {
		sbi.WriteProblem(w, p)
		return
	}
	var frame geo.Frame
	areas, p := s.prepare(&m, &frame)
	if p != nil {
		s.log.Info("subscription rejected", "af_id", m.AfID, "status", p.Status)
		sbi.WriteProblem(w, p)
		return
	}
	id := newID()
	x := &sub{
		id: id, svc: s, log: s.log.With("subscription", id), inbox: make(chan any, 64), done: make(chan struct{}),
		model: m, frame: frame, areas: areas, tracker: track.NewManager(s.cfg.Track), t0: s.now(),
	}
	x.notifier = newNotifier(s.client, x.log, func() string { return x.model.NotifURI },
		func(err error) { x.post(notifFail{err}) })
	s.mu.Lock()
	s.subs[id] = x
	s.mu.Unlock()
	go x.run()
	s.log.Info("subscription created", "subscription", id, "af_id", m.AfID, "mode", m.SensRepParams.RepMode)
	w.Header().Set("Location", s.cfg.APIRoot+APIPrefix+"/subscriptions/"+id)
	sbi.WriteJSON(w, http.StatusCreated, m)
}

// modify handles Nsenf_SensingService_Subscribe, modification (TS 29.545
// 5.2.2.2.3): the JSON Patch is applied to the subscription as a whole or
// not at all, then validated and authorized again.
func (s *Service) modify(w http.ResponseWriter, r *http.Request) {
	x := s.get(r.PathValue("subscriptionId"))
	if x == nil {
		sbi.WriteProblem(w, sbi.NewProblem(http.StatusNotFound, sbi.CauseSubscriptionNotFound, "no such subscription"))
		return
	}
	var ops []jsonpatch.Op
	if p := sbi.ReadJSON(r, sbi.ContentPatchJSON, &ops); p != nil {
		sbi.WriteProblem(w, p)
		return
	}
	if len(ops) == 0 {
		sbi.WriteProblem(w, sbi.NewProblem(http.StatusBadRequest, sbi.CauseMandatoryIEMissing, "empty patch"))
		return
	}
	cur, frame := x.snapshot()
	raw, err := json.Marshal(cur)
	if err != nil {
		sbi.WriteProblem(w, sbi.NewProblem(http.StatusInternalServerError, sbi.CauseSystemFailure, err.Error()))
		return
	}
	var doc any
	if err = json.Unmarshal(raw, &doc); err != nil {
		sbi.WriteProblem(w, sbi.NewProblem(http.StatusInternalServerError, sbi.CauseSystemFailure, err.Error()))
		return
	}
	patched, err := jsonpatch.Apply(doc, ops)
	if err != nil {
		param := ""
		var pe *jsonpatch.Error
		if errors.As(err, &pe) {
			param = pe.Path
		}
		sbi.WriteProblem(w, sbi.NewProblem(http.StatusBadRequest, sbi.CauseMandatoryIEIncorrect, err.Error(),
			models.InvalidParam{Param: param, Reason: err.Error()}))
		return
	}
	if raw, err = json.Marshal(patched); err != nil {
		sbi.WriteProblem(w, sbi.NewProblem(http.StatusBadRequest, sbi.CauseInvalidMsgFormat, err.Error()))
		return
	}
	var m models.SensingServiceSubscription
	if err := json.Unmarshal(raw, &m); err != nil {
		sbi.WriteProblem(w, sbi.NewProblem(http.StatusBadRequest, sbi.CauseInvalidMsgFormat, err.Error()))
		return
	}
	areas, p := s.prepare(&m, &frame)
	if p != nil {
		sbi.WriteProblem(w, p)
		return
	}
	reply := make(chan error, 1)
	select {
	case x.inbox <- updateMsg{model: m, areas: areas, reply: reply}:
	case <-x.done:
		sbi.WriteProblem(w, sbi.NewProblem(http.StatusNotFound, sbi.CauseSubscriptionNotFound, "subscription ended"))
		return
	}
	if err := <-reply; err != nil {
		if errors.Is(err, errEnded) {
			sbi.WriteProblem(w, sbi.NewProblem(http.StatusNotFound, sbi.CauseSubscriptionNotFound, "subscription ended"))
			return
		}
		sbi.WriteProblem(w, sbi.NewProblem(http.StatusInternalServerError, sbi.CauseSystemFailure, err.Error()))
		return
	}
	x.log.Info("subscription modified", "ops", len(ops))
	w.WriteHeader(http.StatusNoContent)
}

// remove handles Nsenf_SensingService_Unsubscribe (TS 29.545 5.2.2.3.2).
func (s *Service) remove(w http.ResponseWriter, r *http.Request) {
	x := s.get(r.PathValue("subscriptionId"))
	if x == nil {
		sbi.WriteProblem(w, sbi.NewProblem(http.StatusNotFound, sbi.CauseSubscriptionNotFound, "no such subscription"))
		return
	}
	x.stop()
	x.log.Info("subscription deleted by the consumer")
	w.WriteHeader(http.StatusNoContent)
}

// snapshot returns a copy of the subscription model and its frame, read
// through the subscription goroutine.
func (x *sub) snapshot() (models.SensingServiceSubscription, geo.Frame) {
	type snap struct {
		m models.SensingServiceSubscription
		f geo.Frame
	}
	ch := make(chan snap, 1)
	x.post(snapshotMsg{func() { ch <- snap{x.model, x.frame} }})
	select {
	case v := <-ch:
		return v.m, v.f
	case <-x.done:
		return x.model, x.frame
	}
}

type snapshotMsg struct{ f func() }
