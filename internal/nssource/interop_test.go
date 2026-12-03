// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nssource_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/auth"
	"github.com/TOSSI-Foundation/tossi-senf/internal/fakegnb"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/models"
	"github.com/TOSSI-Foundation/tossi-senf/internal/ns"
	"github.com/TOSSI-Foundation/tossi-senf/internal/nssource"
	"github.com/TOSSI-Foundation/tossi-senf/internal/sbi"
	"github.com/TOSSI-Foundation/tossi-senf/internal/service"
	"github.com/TOSSI-Foundation/tossi-senf/internal/sim"
)

func h2c(h http.Handler) *httptest.Server {
	ts := httptest.NewUnstartedServer(h)
	p := new(http.Protocols)
	p.SetHTTP1(true)
	p.SetUnencryptedHTTP2(true)
	ts.Config.Protocols = p
	ts.Start()
	return ts
}

// The whole chain over a real Ns interface: emulated gNBs over SCTP with
// NsAP (Ns Setup, Sensing Initiation, Sensing Report, Sensing Abort), the
// SenF processing, and an AF over HTTP/2; results against the truth.
func TestOverNs(t *testing.T) {
	logLevel := slog.LevelWarn
	if os.Getenv("SENF_TEST_LOG") != "" {
		logLevel = slog.LevelInfo
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: logLevel}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	port := 38500 + rand.IntN(400)
	srv, err := ns.Listen(ns.Config{BindAddress: "127.0.0.1", Port: port, SenFName: "tossi-senf-test"}, log)
	if err != nil {
		t.Skipf("SCTP not available: %v", err)
	}
	go func() {
		if serr := srv.Serve(ctx); serr != nil && ctx.Err() == nil {
			t.Error(serr)
		}
	}()

	origin := geo.Geodetic{Lat: 48.1, Lon: 11.6}
	sc := sim.UMaAV(origin, 500, sim.NISTCalibrated)
	sc.DropTargets(rand.New(rand.NewPCG(5, 6)), 3, 500/1.7320508)
	network := fakegnb.NewNetwork(sc, time.Now(), 9, log)
	go func() {
		if rerr := network.Run(ctx, "127.0.0.1", port); rerr != nil {
			t.Error(rerr)
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for len(srv.GNBs()) < 7 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if n := len(srv.GNBs()); n != 7 {
		t.Fatalf("%d gNBs set up, want 7", n)
	}
	for _, g := range srv.GNBs() {
		if len(g.TRPs) != 3 || len(g.Areas) != 1 {
			t.Fatalf("gNB %s: %d TRPs, %d areas", g.Key, len(g.TRPs), len(g.Areas))
		}
	}

	src := nssource.New(srv, log)
	cfg := service.DefaultConfig()
	cfg.MeasurementInterval = 480 * time.Millisecond
	cfg.Tick = 20 * time.Millisecond
	cfg.Auth = auth.Table{AFs: []auth.AF{{AfID: "utm-1", SensingTypes: []models.SensingType{models.ObjectTracking}}}}
	svc := service.New(cfg, src, sbi.NewClient(nil), log)
	api := h2c(svc.Handler())
	defer api.Close()
	defer svc.Close()

	var mu sync.Mutex
	var notes []models.SensingServiceNotification
	af := h2c(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var n models.SensingServiceNotification
		if derr := json.NewDecoder(r.Body).Decode(&n); derr == nil {
			mu.Lock()
			notes = append(notes, n)
			mu.Unlock()
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer af.Close()

	r := 600.0
	sub := models.SensingServiceSubscription{
		AfID: "utm-1", NotifURI: af.URL + "/n", NotifCorreID: "ns-1",
		SensReq: &models.SensingServiceRequirements{SensingType: models.ObjectTracking, TargetSensingArea: []models.TargetSensingArea{{
			TargetArea: models.GeographicArea{Shape: models.ShapePointUncertaintyCircle, Point: &models.GeographicalCoordinates{Lat: origin.Lat, Lon: origin.Lon}, Uncertainty: &r},
		}}},
		SensRepParams: &models.SensingReportingParams{RepMode: models.Periodic, RepInterval: ptr(1), MaxRepNum: ptr(8)},
	}
	body, err := json.Marshal(sub)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, api.URL+service.APIPrefix+"/subscriptions", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", sbi.ContentJSON)
	resp, err := sbi.NewClient(nil).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: %d %s", resp.StatusCode, raw)
	}

	end := time.Now().Add(15 * time.Second)
	for time.Now().Before(end) {
		mu.Lock()
		n := len(notes)
		mu.Unlock()
		if n >= 8 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	mu.Lock()
	got := append([]models.SensingServiceNotification(nil), notes...)
	mu.Unlock()
	if len(got) != 8 || !got[7].TerminationInd {
		t.Fatalf("%d notifications, last %+v", len(got), got[len(got)-1])
	}
	frame := geo.NewFrame(origin)
	matched, objects := 0, 0
	for _, n := range got[3:] {
		for _, res := range n.SensingReport.SensingResults {
			objects++
			p := frame.GeodeticToENU(geo.Geodetic{Lat: res.LocInfo.Point.Lat, Lon: res.LocInfo.Point.Lon, H: *res.LocInfo.Altitude})
			best := math.Inf(1)
			st := res.DetectTime.Sub(network.Start).Seconds()
			for _, tg := range sc.Targets {
				best = math.Min(best, frame.ToENU(sc.Frame.FromENU(tg.At(st))).Sub(p).Norm())
			}
			if best < 10 {
				matched++
			}
		}
	}
	t.Logf("%d of %d reported objects within 10 m of a true drone (%d drones)", matched, objects, len(sc.Targets))
	if objects == 0 || float64(matched)/float64(objects) < 0.9 {
		t.Fatal("results do not match the truth")
	}
}

func ptr(v int) *int { return &v }
