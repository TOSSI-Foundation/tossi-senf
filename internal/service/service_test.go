// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package service_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/auth"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/models"
	"github.com/TOSSI-Foundation/tossi-senf/internal/sbi"
	"github.com/TOSSI-Foundation/tossi-senf/internal/service"
	"github.com/TOSSI-Foundation/tossi-senf/internal/sim"
	"github.com/TOSSI-Foundation/tossi-senf/internal/simsource"
)

const speed = 20 // simulated seconds per second

var origin = geo.Geodetic{Lat: 48.1, Lon: 11.6}

// h2c test server, as TS 29.500 asks HTTP/2
func h2cServer(h http.Handler) *httptest.Server {
	ts := httptest.NewUnstartedServer(h)
	p := new(http.Protocols)
	p.SetHTTP1(true)
	p.SetUnencryptedHTTP2(true)
	ts.Config.Protocols = p
	ts.Start()
	return ts
}

// af collects notifications.
type af struct {
	mu    sync.Mutex
	notes []models.SensingServiceNotification
	srv   *httptest.Server
}

func newAF() *af {
	a := &af{}
	a.srv = h2cServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var n models.SensingServiceNotification
		if err := json.NewDecoder(r.Body).Decode(&n); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		a.mu.Lock()
		a.notes = append(a.notes, n)
		a.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	return a
}

func (a *af) all() []models.SensingServiceNotification {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]models.SensingServiceNotification(nil), a.notes...)
}

func (a *af) waitFor(t *testing.T, d time.Duration, ok func([]models.SensingServiceNotification) bool) []models.SensingServiceNotification {
	t.Helper()
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if n := a.all(); ok(n) {
			return n
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out; notifications: %+v", a.all())
	return nil
}

type env struct {
	svc *service.Service
	src *simsource.Source
	sbi *httptest.Server
	cli *http.Client
	af  *af
	now func() time.Time
	t0  time.Time
}

func newEnv(t *testing.T, targets []sim.Target) *env {
	t.Helper()
	t0 := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	now := simsource.ScaledClock(t0, speed)
	sc := sim.UMaAV(origin, 500, sim.NISTCalibrated)
	if targets == nil {
		sc.DropTargets(newRand(), 5, 500/1.7320508)
	} else {
		sc.Targets = targets
	}
	src := simsource.New(sc, t0, speed, 1, now)
	cfg := service.DefaultConfig()
	cfg.Tick = 10 * time.Millisecond
	cfg.Auth = auth.Table{Suggest: true, AFs: []auth.AF{{
		AfID:         "utm-1",
		SensingTypes: []models.SensingType{models.ObjectDetection, models.ObjectTracking},
	}}}
	svc := service.New(cfg, src, sbi.NewClient(nil), slog.New(slog.NewTextHandler(io.Discard, nil)))
	svc.SetClock(now)
	e := &env{svc: svc, src: src, af: newAF(), now: now, t0: t0}
	e.sbi = h2cServer(svc.Handler())
	cfg.APIRoot = e.sbi.URL
	e.cli = sbi.NewClient(nil)
	t.Cleanup(func() { svc.Close(); e.sbi.Close(); e.af.srv.Close() })
	return e
}

// answer is a response with its body read.
type answer struct {
	StatusCode int
	Header     http.Header
}

func (e *env) do(t *testing.T, method, path, ctype string, body any) (answer, []byte) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, e.sbi.URL+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := e.cli.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return answer{resp.StatusCode, resp.Header}, raw
}

func circle(lat, lon, r float64) models.TargetSensingArea {
	return models.TargetSensingArea{TargetArea: models.GeographicArea{
		Shape: models.ShapePointUncertaintyCircle,
		Point: &models.GeographicalCoordinates{Lat: lat, Lon: lon}, Uncertainty: &r,
	}}
}

func intp(v int) *int { return &v }

func (e *env) subscription(rp *models.SensingReportingParams) models.SensingServiceSubscription {
	return models.SensingServiceSubscription{
		AfID: "utm-1", NotifURI: e.af.srv.URL + "/notify", NotifCorreID: "corr-1",
		SensReq:       &models.SensingServiceRequirements{SensingType: models.ObjectTracking, TargetSensingArea: []models.TargetSensingArea{circle(origin.Lat, origin.Lon, 600)}},
		SensRepParams: rp,
	}
}

func problem(t *testing.T, raw []byte) models.ProblemDetails {
	t.Helper()
	var p models.ProblemDetails
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatalf("problem body %s: %v", raw, err)
	}
	return p
}

func TestErrors(t *testing.T) {
	e := newEnv(t, nil)
	base := APIPath
	ok := e.subscription(&models.SensingReportingParams{RepMode: models.Periodic, RepInterval: intp(2)})

	noURI := ok
	noURI.NotifURI = ""
	resp, raw := e.do(t, "POST", base, sbi.ContentJSON, noURI)
	if p := problem(t, raw); resp.StatusCode != 400 || p.Cause != "MANDATORY_IE_MISSING" || p.InvalidParams[0].Param != "/notifUri" {
		t.Fatalf("missing notifUri: %d %s", resp.StatusCode, raw)
	}
	if a, _ := e.do(t, "POST", base, "text/plain", ok); a.StatusCode != 415 {
		t.Fatalf("media type: %d", a.StatusCode)
	}
	bad := ok
	bad.AfID = "stranger"
	resp, raw = e.do(t, "POST", base, sbi.ContentJSON, bad)
	if p := problem(t, raw); resp.StatusCode != 403 || p.Cause != "SENSING_NOT_AUTHORIZED" {
		t.Fatalf("unknown AF: %d %s", resp.StatusCode, raw)
	}
	far := ok
	far.SensReq = &models.SensingServiceRequirements{TargetSensingArea: []models.TargetSensingArea{circle(48.5, 11.6, 300)}}
	resp, raw = e.do(t, "POST", base, sbi.ContentJSON, far)
	if p := problem(t, raw); resp.StatusCode != 503 || p.Cause != "NO_AVAILABLE_SENE" {
		t.Fatalf("no gNB: %d %s", resp.StatusCode, raw)
	}
	periodicNoInterval := ok
	periodicNoInterval.SensRepParams = &models.SensingReportingParams{RepMode: models.Periodic}
	if a, _ := e.do(t, "POST", base, sbi.ContentJSON, periodicNoInterval); a.StatusCode != 400 {
		t.Fatalf("periodic without interval: %d", a.StatusCode)
	}
	if a, raw := e.do(t, "DELETE", base+"/nope", "", nil); a.StatusCode != 404 || problem(t, raw).Cause != "SUBSCRIPTION_NOT_FOUND" {
		t.Fatalf("delete unknown: %d", a.StatusCode)
	}
	if a, raw := e.do(t, "GET", "/nsenf-other/v1/x", "", nil); a.StatusCode != 404 || problem(t, raw).Cause != "INVALID_API" {
		t.Fatalf("unknown API: %d", a.StatusCode)
	}
	if a, _ := e.do(t, "GET", base, "", nil); a.StatusCode != 405 {
		t.Fatalf("GET: %d", a.StatusCode)
	}
	if e.svc.Count() != 0 {
		t.Fatal("a rejected request left a subscription")
	}
}

const APIPath = service.APIPrefix + "/subscriptions"

// Periodic reports of tracked drones, compared with the truth, ending after
// maxRepNum with the termination indication.
func TestPeriodicAgainstTruth(t *testing.T) {
	e := newEnv(t, nil)
	sub := e.subscription(&models.SensingReportingParams{RepMode: models.Periodic, RepInterval: intp(2), MaxRepNum: intp(6)})
	resp, raw := e.do(t, "POST", APIPath, sbi.ContentJSON, sub)
	if resp.StatusCode != 201 || !strings.Contains(resp.Header.Get("Location"), APIPath+"/") {
		t.Fatalf("create: %d %s", resp.StatusCode, raw)
	}
	notes := e.af.waitFor(t, 5*time.Second, func(n []models.SensingServiceNotification) bool {
		return len(n) == 6
	})
	if !notes[5].TerminationInd || notes[4].TerminationInd {
		t.Fatal("termination indication not on the last report only")
	}
	frame := geo.NewFrame(geo.Geodetic{Lat: origin.Lat, Lon: origin.Lon})
	matched, objects := 0, 0
	for i, n := range notes {
		if n.NotifCorreID != "corr-1" || n.SensingReport == nil {
			t.Fatalf("notification %d: %+v", i, n)
		}
		if i < 3 {
			continue // tracks still confirming
		}
		for _, r := range n.SensingReport.SensingResults {
			objects++
			p := frame.GeodeticToENU(geo.Geodetic{Lat: r.LocInfo.Point.Lat, Lon: r.LocInfo.Point.Lon, H: *r.LocInfo.Altitude})
			best := math.Inf(1)
			for _, tp := range e.src.Truth(frame, *r.DetectTime) {
				best = math.Min(best, tp.Sub(p).Norm())
			}
			if best < 10 {
				matched++
			}
		}
	}
	if objects == 0 || float64(matched)/float64(objects) < 0.9 {
		t.Fatalf("%d of %d reported objects within 10 m of a true drone", matched, objects)
	}
	t.Logf("%d of %d reported objects within 10 m of a true drone", matched, objects)
	time.Sleep(100 * time.Millisecond)
	if e.svc.Count() != 0 || e.src.Running() != 0 {
		t.Fatal("subscription or measurement left after the last report")
	}
}

func TestOneTime(t *testing.T) {
	e := newEnv(t, nil)
	resp, _ := e.do(t, "POST", APIPath, sbi.ContentJSON, e.subscription(nil)) // no sensRepParams: one time
	if resp.StatusCode != 201 {
		t.Fatalf("create: %d", resp.StatusCode)
	}
	e.af.waitFor(t, 5*time.Second, func(n []models.SensingServiceNotification) bool { return len(n) >= 1 })
	time.Sleep(200 * time.Millisecond)
	notes := e.af.all()
	if len(notes) != 1 || !notes[0].TerminationInd || notes[0].SensingReport == nil || len(notes[0].SensingReport.SensingResults) == 0 {
		t.Fatalf("one time report: %+v", notes)
	}
}

// A drone flying into a 150 m zone raises OBJECT_ENTERING_AREA once.
func TestEnteringEvent(t *testing.T) {
	f := geo.NewFrame(origin)
	// starts 400 m south of the zone centre at 100 m, flies north at 25 m/s
	start := geo.Vec3{0, -400, 100}
	e := newEnv(t, []sim.Target{{Pos: start, Vel: geo.Vec3{0, 25, 0}}})
	zone := f.ENUToGeodetic(geo.Vec3{0, 0, 0})
	s := e.subscription(&models.SensingReportingParams{
		RepMode:       models.EventTrigger,
		EventCondList: []models.SensingEventCondition{{EventType: models.EventObjectEntering}},
	})
	s.SensReq.TargetSensingArea = []models.TargetSensingArea{circle(zone.Lat, zone.Lon, 150)}
	if a, raw := e.do(t, "POST", APIPath, sbi.ContentJSON, s); a.StatusCode != 201 {
		t.Fatalf("create: %d %s", a.StatusCode, raw)
	}
	notes := e.af.waitFor(t, 5*time.Second, func(n []models.SensingServiceNotification) bool { return len(n) >= 1 })
	r := notes[0].SensingReport
	if r == nil || len(r.SensingResults) != 1 {
		t.Fatalf("event report: %+v", notes[0])
	}
	// the drone crosses the 150 m circle at t = (400-150)/25 = 10 s; with two
	// rounds of hysteresis the event comes 10 to 14 s after the start
	dt := r.SensingResults[0].DetectTime.Sub(e.t0).Seconds()
	if dt < 9 || dt > 15 {
		t.Fatalf("entering detected at %.1f s", dt)
	}
	time.Sleep(time.Second) // 20 more simulated seconds: no second event while inside
	if n := len(e.af.all()); n != 1 {
		t.Fatalf("%d notifications", n)
	}
}

func TestPatchAndDelete(t *testing.T) {
	e := newEnv(t, nil)
	resp, _ := e.do(t, "POST", APIPath, sbi.ContentJSON, e.subscription(&models.SensingReportingParams{RepMode: models.Periodic, RepInterval: intp(20)}))
	loc := resp.Header.Get("Location")
	path := loc[strings.Index(loc, APIPath):]
	ok := []models.PatchItem{{Op: "replace", Path: "/sensRepParams/repInterval", Value: 2}}
	if a, raw := e.do(t, "PATCH", path, sbi.ContentPatchJSON, ok); a.StatusCode != 204 {
		t.Fatalf("patch: %d %s", a.StatusCode, raw)
	}
	// the new interval is in force: reports every 2 s instead of 20 s
	e.af.waitFor(t, 3*time.Second, func(n []models.SensingServiceNotification) bool { return len(n) >= 2 })
	badOp := []models.PatchItem{{Op: "remove", Path: "/nope"}}
	if a, _ := e.do(t, "PATCH", path, sbi.ContentPatchJSON, badOp); a.StatusCode != 400 {
		t.Fatalf("bad patch: %d", a.StatusCode)
	}
	notMine := []models.PatchItem{{Op: "replace", Path: "/afId", Value: "stranger"}}
	if a, raw := e.do(t, "PATCH", path, sbi.ContentPatchJSON, notMine); a.StatusCode != 403 || problem(t, raw).Cause != "SENSING_NOT_AUTHORIZED" {
		t.Fatalf("unauthorized patch: %d", a.StatusCode)
	}
	if a, _ := e.do(t, "PATCH", path, sbi.ContentJSON, ok); a.StatusCode != 415 {
		t.Fatalf("patch media type: %d", a.StatusCode)
	}
	if a, _ := e.do(t, "DELETE", path, "", nil); a.StatusCode != 204 {
		t.Fatalf("delete: %d", a.StatusCode)
	}
	n := len(e.af.all())
	time.Sleep(300 * time.Millisecond)
	for _, x := range e.af.all() {
		if x.TerminationInd {
			t.Fatal("termination indication after an AF delete")
		}
	}
	if len(e.af.all()) != n || e.svc.Count() != 0 || e.src.Running() != 0 {
		t.Fatal("still reporting or measuring after delete")
	}
}

// The SenF stopping tells each AF its subscription ended, so none waits for notifications from a SenF that is gone
// (live 2026-11-28: subscribed, the SenF restarted with new settings, nothing ever came).
func TestShutdownTellsTheAF(t *testing.T) {
	e := newEnv(t, nil)
	sub := e.subscription(&models.SensingReportingParams{RepMode: models.Periodic, RepInterval: intp(60)})
	if resp, raw := e.do(t, "POST", APIPath, sbi.ContentJSON, sub); resp.StatusCode != 201 {
		t.Fatalf("create: %d %s", resp.StatusCode, raw)
	}
	e.svc.Shutdown(3 * time.Second)
	notes := e.af.waitFor(t, 3*time.Second, func(n []models.SensingServiceNotification) bool {
		return len(n) > 0 && n[len(n)-1].TerminationInd
	})
	if last := notes[len(notes)-1]; !last.TerminationInd || last.Cause != models.CauseUnspecified || e.svc.Count() != 0 {
		t.Fatalf("got %+v, %d subscriptions left", last, e.svc.Count())
	}
}
