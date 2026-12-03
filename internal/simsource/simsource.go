// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package simsource is a service.Source that serves subscriptions from a
// simulated scenario (internal/sim) instead of real gNBs: for tests, demos
// and the comparison with ground truth. It plays the role of the gNBs of
// TS 38.483 (sensing initiation, reports, abort) without the Ns interface.
package simsource

import (
	"math/rand/v2"
	"sync"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/area"
	"github.com/TOSSI-Foundation/tossi-senf/internal/fusion"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/service"
	"github.com/TOSSI-Foundation/tossi-senf/internal/sim"
)

// Source runs one scenario shared by all subscriptions.
type Source struct {
	sc    *sim.Scenario
	start time.Time
	speed float64 // simulated seconds per wall clock second
	now   func() time.Time

	mu   sync.Mutex
	rng  *rand.Rand
	runs map[string]chan struct{}
}

// New returns a source for sc; scenario time 0 is start; speed scales the
// wall clock (1 = real time); now is the clock of the service.
func New(sc *sim.Scenario, start time.Time, speed float64, seed uint64, now func() time.Time) *Source {
	return &Source{sc: sc, start: start, speed: speed, now: now, rng: rand.New(rand.NewPCG(seed, 7)), runs: map[string]chan struct{}{}}
}

// Scenario returns the scenario (ground truth for tests).
func (s *Source) Scenario() *sim.Scenario { return s.sc }

// Available reports ErrNoSenE when no TRP of the scenario covers any part
// of the areas (a vertex or the centre, at 100 m above the ground).
func (s *Source) Available(frame geo.Frame, areas []area.Area) error {
	for _, a := range areas {
		var cx, cy float64
		for _, v := range a.Poly {
			cx += v[0] / float64(len(a.Poly))
			cy += v[1] / float64(len(a.Poly))
			if s.covers(frame, geo.Vec3{v[0], v[1], 100}) {
				return nil
			}
		}
		if s.covers(frame, geo.Vec3{cx, cy, 100}) {
			return nil
		}
	}
	return service.ErrNoSenE
}

func (s *Source) covers(frame geo.Frame, e geo.Vec3) bool {
	p := s.sc.Frame.ToENU(frame.FromENU(e))
	return s.sc.Covering(p) > 0
}

// Start sends a round every req.Interval of scenario time.
func (s *Source) Start(req service.Request, sink service.Sink) error {
	if err := s.Available(req.Frame, req.Areas); err != nil {
		return err
	}
	stop := make(chan struct{})
	s.mu.Lock()
	if old, ok := s.runs[req.ID]; ok {
		close(old)
	}
	s.runs[req.ID] = stop
	s.mu.Unlock()
	// TRPs in the subscription frame
	trps := make([]fusion.TRP, len(s.sc.TRPs))
	for i, site := range s.sc.Sites {
		trps[i] = fusion.NewTRP(site.ID, req.Frame, site.At, s.sc.Radio.Period())
	}
	covering := func(e geo.Vec3) int { return s.sc.Covering(s.sc.Frame.ToENU(req.Frame.FromENU(e))) }
	wall := time.Duration(float64(req.Interval) / s.speed)
	go func() {
		t := time.NewTicker(wall)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				now := s.now()
				st := now.Sub(s.start).Seconds()
				s.mu.Lock()
				pts := s.sc.Points(s.rng, st)
				s.mu.Unlock()
				sink.Round(service.Round{Time: now, TRPs: trps, Points: pts, Covering: covering})
			}
		}
	}()
	return nil
}

// Modify keeps the measurements running (the scenario covers all areas).
func (s *Source) Modify(service.Request) error { return nil }

// Stop ends the measurements of a subscription.
func (s *Source) Stop(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.runs[id]; ok {
		close(c)
		delete(s.runs, id)
	}
}

// Running returns the number of subscriptions being measured.
func (s *Source) Running() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.runs)
}

// Truth returns the true target positions in the given frame at time t.
func (s *Source) Truth(frame geo.Frame, t time.Time) []geo.Vec3 {
	st := t.Sub(s.start).Seconds()
	var out []geo.Vec3
	for _, tg := range s.sc.Targets {
		out = append(out, frame.ToENU(s.sc.Frame.FromENU(tg.At(st))))
	}
	return out
}

// ScaledClock returns a clock running speed times faster than the wall
// clock from start.
func ScaledClock(start time.Time, speed float64) func() time.Time {
	wall := time.Now()
	return func() time.Time {
		return start.Add(time.Duration(float64(time.Since(wall)) * speed))
	}
}
