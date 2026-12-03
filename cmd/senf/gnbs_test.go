// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"math"
	"testing"

	"github.com/TOSSI-Foundation/tossi-senf/internal/gad"
	"github.com/TOSSI-Foundation/tossi-senf/internal/ns"
	"github.com/TOSSI-Foundation/tossi-senf/internal/nsap"
)

// a gNB as Ns Setup carries it: a circle (50 m steps) with an altitude band, a TRP with its position and altitude
func TestTheGnbsAreasAndTRPsAreReadable(t *testing.T) {
	p := gad.Point{Lat: 28.6129409, Lon: 77.2290487}
	g := &ns.GNB{Key: "001-01-19b", Name: "sensing-gnb",
		Areas: []nsap.Area{{Circle: &nsap.Circle{Reference: gad.EncodePoint(p), Radius: 60}, Altitude: &nsap.AltitudeRange{Lower: 0, Higher: 500}}},
		TRPs:  []nsap.TRPInfo{{ID: 1, Position: gad.EncodePointAltitude(p, 20)}}}
	v := viewGNBs([]*ns.GNB{g})
	if len(v) != 1 || len(v[0].Areas) != 1 || len(v[0].TRPs) != 1 {
		t.Fatalf("got %+v", v)
	}
	a := v[0].Areas[0]
	if math.Abs(a.Lat-p.Lat) > 1e-4 || math.Abs(a.Lon-p.Lon) > 1e-4 || a.RadiusM != 3000 || *a.MaxAltM != 500 {
		t.Fatalf("area %+v", a)
	}
	if tr := v[0].TRPs[0]; tr.ID != 1 || math.Abs(tr.Lat-p.Lat) > 1e-4 || tr.AltM != 20 {
		t.Fatalf("trp %+v", tr)
	}
	if v := viewGNBs(nil); v == nil || len(v) != 0 {
		t.Fatalf("no gNB: %v", v)
	}
}
