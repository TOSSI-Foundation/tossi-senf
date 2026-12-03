// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nssource

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/area"
	"github.com/TOSSI-Foundation/tossi-senf/internal/fusion"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/models"
	"github.com/TOSSI-Foundation/tossi-senf/internal/ns"
	"github.com/TOSSI-Foundation/tossi-senf/internal/nsap"
	"github.com/TOSSI-Foundation/tossi-senf/internal/service"
)

// Source runs sensing over the Ns interface.
type Source struct {
	srv      *ns.Server
	log      *slog.Logger
	defaults Defaults
	// FOV is the half width of a TRP's azimuth field of view around its LCS
	// bearing, used for the vote (docs/senf-math.md 4.4).
	FOV float64

	mu   sync.Mutex
	runs map[string]*run
}

// New returns a source on an Ns server.
func New(srv *ns.Server, log *slog.Logger) *Source {
	return &Source{srv: srv, log: log.With("part", "sensing"), defaults: DefaultSigmas, FOV: 60 * deg, runs: map[string]*run{}}
}

// gnbView is a gNB seen from a subscription frame.
type gnbView struct {
	g     *ns.GNB
	areas []area.Area
	trps  []fusion.TRP // index = position in the round's TRP list
	ids   []int        // NsAP TRP ids of trps
	cover []func(geo.Vec3) bool
}

func (s *Source) view(g *ns.GNB, frame geo.Frame, base int) gnbView {
	v := gnbView{g: g}
	for _, a := range g.Areas {
		if ar, err := AreaFromNsAP(a, frame); err == nil {
			v.areas = append(v.areas, ar)
		}
	}
	for _, t := range g.TRPs {
		tr, at, ok := TRPFrom(fmt.Sprintf("%s/%d", g.Key, t.ID), t, frame)
		if !ok {
			continue
		}
		v.trps = append(v.trps, tr)
		v.ids = append(v.ids, t.ID)
		local := geo.NewFrame(at)
		lcs := t.LCS
		areas := v.areas
		fov := s.FOV
		v.cover = append(v.cover, func(p geo.Vec3) bool {
			in := len(areas) == 0
			for _, a := range areas {
				if a.HorizontallyContainsENU(p) {
					in = true
				}
			}
			if !in || lcs == nil {
				return in
			}
			az, _, _ := geo.Angles(local.ToENU(frame.FromENU(p)))
			return math.Abs(geo.Wrap(az-float64(lcs.Bearing)/10*deg, 2*math.Pi)) <= fov
		})
	}
	_ = base
	return v
}

func (v gnbView) serves(targets []area.Area) bool {
	for _, a := range v.areas {
		for _, t := range targets {
			if a.Intersects(t) {
				return true
			}
		}
	}
	return false
}

// Available reports ErrNoSenE when no registered gNB's supported area
// overlaps a target area (TS 23.137 5.2.2).
func (s *Source) Available(frame geo.Frame, areas []area.Area) error {
	for _, g := range s.srv.GNBs() {
		if s.view(g, frame, 0).serves(areas) {
			return nil
		}
	}
	return service.ErrNoSenE
}

// run is one subscription's measurements.
type run struct {
	id       string
	src      *Source
	sink     service.Sink
	interval time.Duration

	mu      sync.Mutex
	gnbs    map[string]*member
	trps    []fusion.TRP
	cover   []func(geo.Vec3) bool
	round   []fusion.Point
	got     map[string]bool
	at      time.Time
	timer   *time.Timer
	stopped bool
}

// member is one gNB of a run.
type member struct {
	g      *ns.GNB
	measID int
	trpIdx map[int]int // NsAP TRP id -> index in run.trps
	failed bool
}

// Start selects the gNBs and sends them SENSING REQUEST.
func (s *Source) Start(req service.Request, sink service.Sink) error {
	nsArea, err := s.nsArea(req)
	if err != nil {
		return err
	}
	r := &run{id: req.ID, src: s, sink: sink, interval: req.Interval, gnbs: map[string]*member{}, got: map[string]bool{}}
	var chosen []gnbView
	for _, g := range s.srv.GNBs() {
		v := s.view(g, req.Frame, 0)
		if v.serves(req.Areas) {
			chosen = append(chosen, v)
		}
	}
	if len(chosen) == 0 {
		return service.ErrNoSenE
	}
	for _, v := range chosen {
		m := &member{g: v.g, trpIdx: map[int]int{}}
		for i, tr := range v.trps {
			m.trpIdx[v.ids[i]] = len(r.trps)
			r.trps = append(r.trps, tr)
			r.cover = append(r.cover, v.cover[i])
		}
		r.gnbs[v.g.Key] = m
	}
	sr := nsap.SensingRequest{
		Mode: nsap.ReportingMode{Kind: nsap.ReportPeriodic, Interval: Interval(req.Interval)},
		Area: nsArea, Type: nsap.MeasurePoints, Perf: perf(req.Perf),
	}
	started := 0
	for key, m := range r.gnbs {
		id, _, err := s.srv.StartMeasurement(m.g, sr, r)
		if err != nil {
			s.log.Warn("sensing request refused", "gnb", key, "err", err)
			m.failed = true
			continue
		}
		m.measID = id
		started++
	}
	if started == 0 {
		return service.ErrNoSenE
	}
	s.mu.Lock()
	s.runs[req.ID] = r
	s.mu.Unlock()
	s.log.Info("sensing started", "subscription", req.ID, "gnbs", started, "trps", len(r.trps))
	return nil
}

// nsArea codes the first target area of the request (TS 38.483 V0.1.0
// carries one Target Service Area per SENSING REQUEST).
func (s *Source) nsArea(req service.Request) (nsap.Area, error) {
	if len(req.Areas) == 0 {
		return nsap.Area{}, errors.New("nssource: no target area")
	}
	a := req.Areas[0]
	pts := make([]models.GeographicalCoordinates, 0, 15)
	step := max(1, (len(a.Poly)+14)/15)
	for i := 0; i < len(a.Poly) && len(pts) < 15; i += step {
		g := a.Frame.ENUToGeodetic(geo.Vec3{a.Poly[i][0], a.Poly[i][1], 0})
		pts = append(pts, models.GeographicalCoordinates{Lat: g.Lat, Lon: g.Lon})
	}
	var alt *models.SensingAltitudeRange
	if !math.IsInf(a.MaxAlt, 1) {
		lo := math.Max(a.MinAlt, -450)
		alt = &models.SensingAltitudeRange{MaxAltitude: math.Min(a.MaxAlt, 10000), MinAltitude: &lo}
	}
	return AreaToNsAP(models.GeographicArea{Shape: models.ShapePolygon, PointList: pts}, alt)
}

// perf maps the requested sensing performance parameters to the NsAP
// enumerations: the coarsest value not above the request (TS 23.137 5.6).
func perf(p *models.SensingPerfParams) *nsap.PerfParams {
	if p == nil {
		return nil
	}
	out := nsap.NoPerf
	pick := func(v *float64, steps []float64, scale float64) int {
		if v == nil {
			return -1
		}
		best := -1
		for i, s := range steps {
			if s <= *v*scale {
				best = i
			}
		}
		if best < 0 {
			best = 0
		}
		return best
	}
	if a := p.AccPositioningEst; a != nil {
		out.HorizontalAcc = pick(a.HorizontalAcc, nsap.PerfHorizontalAcc, 1)
		out.VerticalAcc = pick(a.VerticalAcc, nsap.PerfVerticalAcc, 1)
	}
	if a := p.AccVelocityEst; a != nil {
		out.VelocityHAcc = pick(a.VelocityAcc, nsap.PerfVelocityHAcc, 1)
	}
	out.MissedDetection = pick(p.MissDetectProb, nsap.PerfMissed, 100)
	out.FalseAlarm = pick(p.FalseAlarmProb, nsap.PerfFalseAlarm, 100)
	return &out
}

// Modify sends SENSING MODIFICATION REQUEST with the new area.
func (s *Source) Modify(req service.Request) error {
	s.mu.Lock()
	r := s.runs[req.ID]
	s.mu.Unlock()
	if r == nil {
		return nil
	}
	a, err := s.nsArea(req)
	if err != nil {
		return err
	}
	r.mu.Lock()
	members := make([]*member, 0, len(r.gnbs))
	for _, m := range r.gnbs {
		if !m.failed {
			members = append(members, m)
		}
	}
	r.mu.Unlock()
	for _, m := range members {
		if err := s.srv.ModifyMeasurement(m.g, nsap.SensingModificationRequest{MeasurementID: m.measID, Area: &a, Perf: perf(req.Perf)}); err != nil {
			s.log.Warn("sensing modification refused", "gnb", m.g.Key, "err", err)
		}
	}
	return nil
}

// Stop sends SENSING ABORT to the gNBs of a subscription.
func (s *Source) Stop(id string) {
	s.mu.Lock()
	r := s.runs[id]
	delete(s.runs, id)
	s.mu.Unlock()
	if r == nil {
		return
	}
	r.mu.Lock()
	r.stopped = true
	if r.timer != nil {
		r.timer.Stop()
	}
	members := make([]*member, 0, len(r.gnbs))
	for _, m := range r.gnbs {
		if !m.failed {
			members = append(members, m)
		}
	}
	r.mu.Unlock()
	for _, m := range members {
		s.srv.AbortMeasurement(m.g, m.measID)
	}
	s.log.Info("sensing stopped", "subscription", id)
}

// Report collects the points of a SENSING REPORT into the current round.
func (r *run) Report(g *ns.GNB, rep nsap.SensingReport, at time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := r.gnbs[g.Key]
	if r.stopped || m == nil || rep.Results.Objects {
		return // Level D reports are not used yet
	}
	t := at
	for _, tm := range rep.Results.TRPs {
		if tm.Time.NTP != nil {
			t = NTPToTime(*tm.Time.NTP)
		}
		idx, ok := m.trpIdx[tm.TRPID]
		if !ok {
			continue
		}
		for _, port := range tm.Ports {
			for _, p := range port.Points {
				r.round = append(r.round, PointFrom(p, idx, r.src.defaults))
			}
		}
	}
	if r.got[g.Key] {
		// a second report before the round closed: close the old round first
		r.flushLocked()
	}
	if len(r.got) == 0 {
		r.at = t
		r.timer = time.AfterFunc(r.interval/2, func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.flushLocked()
		})
	}
	r.got[g.Key] = true
	if t.After(r.at) {
		r.at = t
	}
	live := 0
	for _, x := range r.gnbs {
		if !x.failed {
			live++
		}
	}
	if len(r.got) >= live {
		r.flushLocked()
	}
}

func (r *run) flushLocked() {
	if len(r.got) == 0 || r.stopped {
		return
	}
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	cover := r.cover
	round := service.Round{Time: r.at, TRPs: r.trps, Points: r.round, Covering: func(p geo.Vec3) int {
		n := 0
		for _, c := range cover {
			if c(p) {
				n++
			}
		}
		return n
	}}
	r.round, r.got = nil, map[string]bool{}
	go r.sink.Round(round)
}

// Failed handles a SENSING FAILURE INDICATION or a lost gNB: the
// subscription fails when no gNB is left (TS 23.137 6.2.3 note 2).
func (r *run) Failed(g *ns.GNB, id int, cause nsap.Cause) {
	r.mu.Lock()
	m := r.gnbs[g.Key]
	if m != nil {
		m.failed = true
	}
	left := 0
	for _, x := range r.gnbs {
		if !x.failed {
			left++
		}
	}
	stopped := r.stopped
	r.mu.Unlock()
	r.src.log.Warn("gNB stopped sensing", "subscription", r.id, "gnb", g.Key, "cause", cause.String(), "left", left)
	if left == 0 && !stopped {
		r.sink.Failed(models.CauseUnspecified, "all sensing entities stopped: "+cause.String())
	}
}
