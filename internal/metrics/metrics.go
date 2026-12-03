// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package metrics computes the TR 38.765 clause 4.1 sensing metrics
// (docs/senf-math.md clause 8).
package metrics

import (
	"math"
	"sort"

	"github.com/TOSSI-Foundation/tossi-senf/internal/assign"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
)

// Object is a true target or a reported object.
type Object struct {
	Pos, Vel geo.Vec3
	HasVel   bool
}

// Accumulator collects drops (or rounds).
type Accumulator struct {
	Gate float64 // association distance, m

	mdSum, mdN   float64 // missed detection: sum of D_n/M_n, drops with targets
	fa1Hit, fa1N float64 // false alarm type 1: drops without targets
	fa2Sum, fa2N float64 // false alarm type 2: sum of F_n/K_n, drops with objects and targets
	H, V, Vel    []float64
}

// Add evaluates one drop with one to one association by the Hungarian
// algorithm on 3D distance within the gate (TR 38.765 4.1).
func (a *Accumulator) Add(truth, reported []Object) {
	if len(truth) == 0 {
		a.fa1N++
		if len(reported) > 0 {
			a.fa1Hit++
		}
		return
	}
	cost := make([][]float64, len(truth))
	for i, t := range truth {
		cost[i] = make([]float64, len(reported))
		for j, r := range reported {
			d := t.Pos.Sub(r.Pos).Norm()
			if d > a.Gate {
				d = assign.Forbidden
			}
			cost[i][j] = d
		}
	}
	m := assign.Solve(cost)
	missed, matched := 0, 0
	for i, j := range m {
		if j < 0 {
			missed++
			continue
		}
		matched++
		t, r := truth[i], reported[j]
		a.H = append(a.H, math.Hypot(t.Pos[0]-r.Pos[0], t.Pos[1]-r.Pos[1]))
		a.V = append(a.V, math.Abs(t.Pos[2]-r.Pos[2]))
		if r.HasVel {
			a.Vel = append(a.Vel, t.Vel.Sub(r.Vel).Norm())
		}
	}
	a.mdSum += float64(missed) / float64(len(truth))
	a.mdN++
	if len(reported) > 0 {
		a.fa2Sum += float64(len(reported)-matched) / float64(len(reported))
		a.fa2N++
	}
}

// MissedDetection returns the missed detection probability.
func (a *Accumulator) MissedDetection() float64 { return ratio(a.mdSum, a.mdN) }

// FalseAlarm1 returns the type 1 false alarm probability.
func (a *Accumulator) FalseAlarm1() float64 { return ratio(a.fa1Hit, a.fa1N) }

// FalseAlarm2 returns the type 2 false alarm probability.
func (a *Accumulator) FalseAlarm2() float64 { return ratio(a.fa2Sum, a.fa2N) }

func ratio(x, n float64) float64 {
	if n == 0 {
		return math.NaN()
	}
	return x / n
}

// Percentile returns the p-th percentile (0..100) with linear
// interpolation between closest ranks, numpy's default method.
func Percentile(xs []float64, p float64) float64 {
	if len(xs) == 0 {
		return math.NaN()
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	h := (float64(len(s)) - 1) * p / 100
	lo := math.Floor(h)
	hi := math.Ceil(h)
	return s[int(lo)] + (h-lo)*(s[int(hi)]-s[int(lo)])
}
