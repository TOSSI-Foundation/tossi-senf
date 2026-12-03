// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package sim_test

import (
	"math/rand/v2"
	"testing"

	"github.com/TOSSI-Foundation/tossi-senf/internal/fusion"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/metrics"
	"github.com/TOSSI-Foundation/tossi-senf/internal/sim"
	"github.com/TOSSI-Foundation/tossi-senf/internal/track"
)

// TestObjectives runs the SenF processing (fusion and tracking) on the
// TR 38.765 Annex A UAV scenario with the generator calibrated to published
// single TRP results (sim.NISTCalibrated) and checks the TR 38.765 table
// 4.2-1 objectives on the confirmed tracks: missed detection and false
// alarm (type 2) 5 %, horizontal and vertical error 10 m and velocity error
// 5 m/s at 90 %. tools/simeval runs the same with more drops.
func TestObjectives(t *testing.T) {
	if testing.Short() {
		t.Skip("component test")
	}
	rng := rand.New(rand.NewPCG(7, 99))
	acc := metrics.Accumulator{Gate: 20}
	for d := 0; d < 80; d++ {
		sc := sim.UMaAV(geo.Geodetic{Lat: 48.1, Lon: 11.6}, 500, sim.NISTCalibrated)
		sc.DropTargets(rng, 5, 500/1.7320508)
		m := track.NewManager(track.DefaultConfig)
		for k := 0; k < 10; k++ {
			tm := float64(k) * 1.024
			m.Step(tm, sc.TRPs, fusion.Round(sc.TRPs, sc.Points(rng, tm), fusion.DefaultParams, sc.Covering))
			if k < 5 {
				continue
			}
			var truth, rep []metrics.Object
			for _, tg := range sc.Targets {
				if sc.Covering(tg.At(tm)) > 0 {
					truth = append(truth, metrics.Object{Pos: tg.At(tm), Vel: tg.Vel})
				}
			}
			for _, tr := range m.Confirmed() {
				rep = append(rep, metrics.Object{Pos: tr.State.Position(), Vel: tr.Velocity(), HasVel: true})
			}
			acc.Add(truth, rep)
		}
	}
	md, fa := acc.MissedDetection(), acc.FalseAlarm2()
	h, v, vel := metrics.Percentile(acc.H, 90), metrics.Percentile(acc.V, 90), metrics.Percentile(acc.Vel, 90)
	t.Logf("missed %.1f %%, false alarm %.1f %%, H90 %.2f m, V90 %.2f m, velocity90 %.2f m/s (%d pairs)",
		100*md, 100*fa, h, v, vel, len(acc.H))
	if md > 0.05 || fa > 0.05 || h > 10 || v > 10 || vel > 5 {
		t.Fatal("TR 38.765 objectives not met")
	}
}
