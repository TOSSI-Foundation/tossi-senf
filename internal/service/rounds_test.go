// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"testing"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/fusion"
)

// the last rounds are kept, each with its strongest points, angles in degrees and power in dB
func TestTheLastRoundsAreKept(t *testing.T) {
	s := &Service{}
	t0 := time.Unix(0, 0)
	for i := 0; i < keptRounds+5; i++ {
		s.keepRound(Round{Time: t0.Add(time.Duration(i) * time.Second), Points: []fusion.Point{{Range: 120, Vr: -3.5, Az: 0.5, Power: 100}}})
	}
	r := s.Rounds()
	if len(r) != keptRounds || !r[0].At.Equal(t0.Add(5*time.Second)) {
		t.Fatalf("%d rounds, first at %v", len(r), r[0].At)
	}
	p := r[len(r)-1].Points[0]
	if p.RangeM != 120 || p.VrMps != -3.5 || p.PowerDB != 20 || p.AzDeg < 28.6 || p.AzDeg > 28.7 {
		t.Fatalf("point %+v", p)
	}
	many := make([]fusion.Point, keptPerRound+50)
	for i := range many {
		many[i] = fusion.Point{Range: float64(i), Power: float64(i + 1)}
	}
	s.keepRound(Round{Time: t0, Points: many})
	last := s.Rounds()[keptRounds-1].Points
	if len(last) != keptPerRound || last[0].RangeM != float64(keptPerRound+49) {
		t.Fatalf("kept %d, strongest %v", len(last), last[0].RangeM)
	}
}
