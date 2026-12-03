// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package fakegnb

import (
	"context"
	"math"
	"math/rand/v2"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/fusion"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/nsap"
	"github.com/TOSSI-Foundation/tossi-senf/internal/nssource"
	"github.com/TOSSI-Foundation/tossi-senf/internal/radar"
)

// WaveformPoints returns the Level C points of all TRPs for the CPI centred
// on scenario time st, from the waveform emulation (internal/radar,
// docs/senf-math.md 7.4 to 7.8) instead of the error model of 7.3a: each
// TRP synthesizes the echoes of the targets in range at every resource
// element and receive element and runs the mono-static processing.
// Estimates outside the sector (azimuth more than 60 degrees off the
// boresight) or below the ground are dropped, as in [NIST-M] IV-G.
func (n *Network) WaveformPoints(st float64, rng *rand.Rand) []fusion.Point {
	c := *n.Waveform
	sc := n.Scenario
	t0 := st - c.CPI()/2
	var pts []fusion.Point
	for i, site := range sc.Sites {
		lf := geo.NewFrame(site.At)
		var targets []radar.Target
		for _, tg := range sc.Targets {
			pos := lf.ToENU(sc.Frame.FromENU(tg.At(t0)))
			if pos.Norm() > c.RMax+50 {
				continue
			}
			targets = append(targets, radar.Target{
				Pos: pos, Vel: lf.Rotate(sc.Frame.Unrotate(tg.Vel)),
				RCS:   radar.DrawRCS(rng, sc.Radio.RCSMeanDBsm, sc.Radio.RCSSpreadDB),
				Phase: rng.Float64() * 2 * math.Pi,
			})
		}
		trp := radar.TRP{Orient: geo.Orientation{Bearing: site.Boresight}}
		for _, d := range c.Sense(trp, targets, rng) {
			if math.Abs(geo.Wrap(d.Az-site.Boresight, 2*math.Pi)) > 60*deg || site.At.H+d.Range*math.Cos(d.Zen) < 0 {
				continue
			}
			pts = append(pts, fusion.Point{
				TRP: i, Range: d.Range, Az: d.Az, Zen: d.Zen, Vr: d.Vr,
				SigR: d.SigR, SigAz: d.SigAz, SigZen: d.SigZen, SigVr: d.SigVr, Power: d.SNR,
			})
		}
	}
	return pts
}

// active is a periodic measurement of a gNB in waveform mode.
type active struct {
	g        *gnb
	id       int
	interval time.Duration
}

// drive runs the waveform rounds: for scenario times st = k * interval it
// computes the points of every TRP and sends each gNB with a running
// measurement a SENSING REPORT stamped with the CPI centre. A round takes
// longer than real time when many TRPs are emulated; the driver then runs
// behind the wall clock (the SenF tracks on the time stamps) and never
// ahead of it.
func (n *Network) drive(ctx context.Context) {
	rng := rand.New(rand.NewPCG(n.seed, 29))
	var st float64
	for ctx.Err() == nil {
		n.mu.Lock()
		meas := append([]active(nil), n.running...)
		n.mu.Unlock()
		if len(meas) == 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(50 * time.Millisecond):
			}
			st = time.Since(n.Start).Seconds()
			continue
		}
		interval := meas[0].interval
		// do not run ahead of real time: the CPI must have ended
		if wait := time.Until(n.Start.Add(time.Duration((st + n.Waveform.CPI()/2) * float64(time.Second)))); wait > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
		began := time.Now()
		var pts []fusion.Point
		if n.Points != nil {
			pts, st = n.Points(st, rng)
		} else {
			pts = n.WaveformPoints(st, rng)
		}
		at := n.Start.Add(time.Duration(st * float64(time.Second)))
		for _, m := range meas {
			if err := m.g.send(nsap.SensingReport{MeasurementID: m.id, Results: m.g.resultsFrom(pts, at)}, 1); err != nil {
				m.g.log.Warn("report not sent", "err", err)
			}
		}
		n.Log.Info("waveform round", "scenario_s", math.Round(st*1000)/1000, "points", len(pts),
			"took", time.Since(began).Round(time.Millisecond), "behind", time.Since(at).Round(time.Millisecond))
		st += interval.Seconds()
	}
}

// resultsFrom builds this gNB's Level C results from the points of all
// TRPs, stamped at.
func (g *gnb) resultsFrom(pts []fusion.Point, at time.Time) nsap.Results {
	ntp := nssource.TimeToNTP(at)
	ms := at.UnixMilli()
	ts := nsap.TimeStamp{SFN: int((ms / 10) % 1024), SCS: 1, Slot: int((ms % 10) * 2), NTP: &ntp}
	var out nsap.Results
	for j, i := range g.trps {
		var mine []nsap.Point
		for _, p := range pts {
			if p.TRP == i {
				mine = append(mine, nssource.PointTo(p))
			}
		}
		out.TRPs = append(out.TRPs, nsap.TRPMeasurement{TRPID: j + 1, Time: ts, Ports: []nsap.PortPoints{{Port: 0, Points: mine}}})
	}
	return out
}
