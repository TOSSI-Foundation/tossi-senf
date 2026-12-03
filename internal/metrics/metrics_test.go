// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package metrics

import (
	"math"
	"testing"

	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/testvec"
)

func TestPercentileAgainstNumpy(t *testing.T) {
	var cases []struct {
		X    []float64 `json:"x"`
		P, V float64
	}
	testvec.Load(t, "metrics", &cases)
	for i, c := range cases {
		if got := Percentile(c.X, c.P); math.Abs(got-c.V) > 1e-12*math.Max(1, c.V) {
			t.Fatalf("%d: p%g = %g, numpy %g", i, c.P, got, c.V)
		}
	}
}

// Hand computed example of TR 38.765 4.1.
func TestDefinitions(t *testing.T) {
	a := Accumulator{Gate: 20}
	tr := []Object{{Pos: geo.Vec3{0, 0, 100}}, {Pos: geo.Vec3{100, 0, 100}}}
	// drop 1: one target found 3-4-0 m off, one missed, one false object
	a.Add(tr, []Object{{Pos: geo.Vec3{3, 4, 100}}, {Pos: geo.Vec3{500, 0, 100}}})
	// drop 2: both found exactly
	a.Add(tr, []Object{{Pos: geo.Vec3{0, 0, 100}}, {Pos: geo.Vec3{100, 0, 100}}})
	// drop 3 and 4: no targets, one with a false object
	a.Add(nil, []Object{{}})
	a.Add(nil, nil)
	if a.MissedDetection() != 0.25 || a.FalseAlarm2() != 0.25 || a.FalseAlarm1() != 0.5 {
		t.Fatalf("md %g fa2 %g fa1 %g", a.MissedDetection(), a.FalseAlarm2(), a.FalseAlarm1())
	}
	if len(a.H) != 3 || a.H[0] != 5 {
		t.Fatalf("errors %v", a.H)
	}
}
