// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Command simeval runs the TR 38.765 Annex A UAV scenario through the
// Level C generator and the SenF processing (fusion and tracking) and
// prints the TR 38.765 clause 4.1 metrics:
//
//	single: what one TRP reports on its own (to calibrate the generator
//	        against published single TRP results)
//	senf:   confirmed tracks of the SenF from all TRPs
package main

import (
	"flag"
	"fmt"
	"math/rand/v2"
	"os"

	"github.com/TOSSI-Foundation/tossi-senf/internal/fusion"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/metrics"
	"github.com/TOSSI-Foundation/tossi-senf/internal/sim"
	"github.com/TOSSI-Foundation/tossi-senf/internal/track"
)

func main() {
	drops := flag.Int("drops", 200, "drops")
	rounds := flag.Int("rounds", 10, "rounds per drop (SenF)")
	from := flag.Int("eval-from", 5, "first round evaluated (SenF)")
	interval := flag.Float64("interval", 1.024, "round interval, s")
	// the calibration chosen sets the defaults of the radio flags below
	base := sim.NISTCalibrated
	for _, a := range os.Args[1:] {
		if a == "-baseline2" || a == "--baseline2" {
			base = sim.NISTCalibrated37
		}
	}
	flag.Bool("baseline2", false, "use the 37 dBm calibration (TR 38.765 baseline 2)")
	power := flag.Float64("power", base.TxPowerDBm, "Tx power, dBm")
	proc := flag.Float64("proc", base.ProcGainDB, "processing gain, dB")
	floor := flag.Float64("angle-floor", base.AngleFloorDeg, "azimuth error floor, degrees")
	zfloor := flag.Float64("zenith-floor", base.ZenithFloorDeg, "zenith error floor, degrees")
	fa := flag.Float64("false", base.FalsePerRound, "false points per TRP and round")
	mp := flag.Float64("multipath", base.MultipathP, "multipath probability")
	seed := flag.Uint64("seed", 1, "seed")
	sscale := flag.Float64("sigma-scale", 1, "reported sigma / true sigma (gNB accuracy misreported)")
	diag := flag.Bool("diag", false, "print a breakdown of false tracks and missed targets")
	tvote := flag.Bool("tentative-vote", track.DefaultConfig.TentativeVote, "tentative tracks only take voted groups")
	initx := flag.Float64("init-exclusion", track.DefaultConfig.InitExclusion, "m")
	flag.Parse()

	r := base
	r.SigmaScale = *sscale
	r.TxPowerDBm, r.ProcGainDB, r.FalsePerRound, r.MultipathP, r.AngleFloorDeg, r.ZenithFloorDeg = *power, *proc, *fa, *mp, *floor, *zfloor
	rng := rand.New(rand.NewPCG(*seed, 99))
	origin := geo.Geodetic{Lat: 48.1, Lon: 11.6, H: 0}

	single := metrics.Accumulator{Gate: 20}
	senf := metrics.Accumulator{Gate: 20}
	for d := 0; d < *drops; d++ {
		sc := sim.UMaAV(origin, 500, r)
		sc.DropTargets(rng, 5, 500/1.7320508)

		// single TRP: TRP 0 of the centre site, its own detections, first round
		var truth0 []metrics.Object
		for _, tg := range sc.Targets {
			if sc.Covers(0, tg.Pos) {
				truth0 = append(truth0, metrics.Object{Pos: tg.Pos, Vel: tg.Vel})
			}
		}
		var rep0 []metrics.Object
		for _, det := range fusion.Detect(sc.TRPs, onlyTRP(sc.Points(rng, 0), 0), fusion.DefaultParams) {
			rep0 = append(rep0, metrics.Object{Pos: det.Pos})
		}
		single.Add(truth0, rep0)

		// SenF: all TRPs, tracking over rounds
		cfg := track.DefaultConfig
		cfg.TentativeVote, cfg.InitExclusion = *tvote, *initx
		m := track.NewManager(cfg)
		for k := 0; k < *rounds; k++ {
			t := float64(k) * *interval
			pts := sc.Points(rng, t)
			lastSeen = seenBy(sc, pts, t)
			groups := fusion.Round(sc.TRPs, pts, fusion.DefaultParams, sc.Covering)
			m.Step(t, sc.TRPs, groups)
			if k < *from {
				continue
			}
			var truth, rep []metrics.Object
			var seen []int
			for ti, tg := range sc.Targets {
				if sc.Covering(tg.At(t)) > 0 {
					truth = append(truth, metrics.Object{Pos: tg.At(t), Vel: tg.Vel})
					seen = append(seen, lastSeen[ti])
				}
			}
			for _, tr := range m.Confirmed() {
				rep = append(rep, metrics.Object{Pos: tr.State.Position(), Vel: tr.Velocity(), HasVel: true})
			}
			senf.Add(truth, rep)
			diagnose(truth, rep, seen)
		}
	}
	report("single TRP (generator)", &single)
	report("SenF tracks", &senf)
	if *diag {
		fmt.Printf("false tracks by distance to the nearest true target: <20 m %d, 20-50 m %d, >50 m %d\n", dup[0], dup[1], dup[2])
		fmt.Printf("missed targets by TRPs that detected them that round: 0: %d, 1: %d, >=2: %d; with a track 20-60 m away: %d\n", miss[0], miss[1], miss[2], missNear)
	}
}

var (
	dup, miss [3]int
	missNear  int
)

// diagnose classifies the false tracks and missed targets of one round.
func diagnose(truth, rep []metrics.Object, seen []int) {
	for _, r := range rep {
		best := 1e9
		for _, t := range truth {
			if d := t.Pos.Sub(r.Pos).Norm(); d < best {
				best = d
			}
		}
		if best <= 20 {
			// may be the associated one; counted below only if extra
			continue
		}
		switch {
		case best <= 50:
			dup[1]++
		default:
			dup[2]++
		}
	}
	// duplicates: more reported objects within 20 m of a target than one
	for _, t := range truth {
		n := 0
		for _, r := range rep {
			if t.Pos.Sub(r.Pos).Norm() <= 20 {
				n++
			}
		}
		if n > 1 {
			dup[0] += n - 1
		}
	}
	for i, t := range truth {
		found := false
		for _, r := range rep {
			if t.Pos.Sub(r.Pos).Norm() <= 20 {
				found = true
			}
		}
		if !found {
			near := false
			for _, r := range rep {
				if t.Pos.Sub(r.Pos).Norm() <= 60 {
					near = true
				}
			}
			if near {
				missNear++
			}
			k := seen[i]
			if k > 2 {
				k = 2
			}
			miss[k]++
		}
	}
}

var lastSeen []int

// seenBy counts, per target, the TRPs with a point within 20 m of it.
func seenBy(sc *sim.Scenario, pts []fusion.Point, t float64) []int {
	out := make([]int, len(sc.Targets))
	for ti, tg := range sc.Targets {
		trps := map[int]bool{}
		for _, p := range pts {
			if fusion.Locate(sc.TRPs[p.TRP], p).Pos.Sub(tg.At(t)).Norm() <= 20 {
				trps[p.TRP] = true
			}
		}
		out[ti] = len(trps)
	}
	return out
}

func onlyTRP(pts []fusion.Point, i int) []fusion.Point {
	var out []fusion.Point
	for _, p := range pts {
		if p.TRP == i {
			out = append(out, p)
		}
	}
	return out
}

func report(name string, a *metrics.Accumulator) {
	fmt.Printf("%-24s missed %5.1f %%  false(2) %5.1f %%  H90 %6.2f m  V90 %6.2f m  vel90 %6.2f m/s  (n=%d)\n",
		name, 100*a.MissedDetection(), 100*a.FalseAlarm2(), metrics.Percentile(a.H, 90),
		metrics.Percentile(a.V, 90), metrics.Percentile(a.Vel, 90), len(a.H))
}
