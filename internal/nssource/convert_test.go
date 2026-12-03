// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nssource

import (
	"math"
	"testing"

	"github.com/TOSSI-Foundation/tossi-senf/internal/fusion"
	"github.com/TOSSI-Foundation/tossi-senf/internal/gad"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/nsap"
)

// The TRP position variance is the quantization of its code, step^2/12 per
// axis, with the metres per step taken from the geo ENU conversion.
func TestTRPPositionVariance(t *testing.T) {
	at := geo.Geodetic{Lat: 48.1, Lon: 11.6, H: 25}
	frame := geo.NewFrame(at)
	// metres per degree, from ENU offsets of small steps
	n := frame.GeodeticToENU(geo.Geodetic{Lat: at.Lat + 1e-6, Lon: at.Lon, H: at.H})[1] / 1e-6
	e := frame.GeodeticToENU(geo.Geodetic{Lat: at.Lat, Lon: at.Lon + 1e-6, H: at.H})[0] / 1e-6
	check := func(name string, got geo.Vec3, latStep, lonStep, altStep float64) {
		t.Helper()
		se, sn := lonStep*e, latStep*n
		want := geo.Vec3{se * se / 12, sn * sn / 12, altStep * altStep / 12}
		for i := range got {
			if math.Abs(got[i]-want[i]) > 1e-6*want[i] {
				t.Fatalf("%s: variance %v, want %v", name, got, want)
			}
		}
	}
	trp, pos, ok := TRPFrom("g/1", nsap.TRPInfo{ID: 1, Position: gad.EncodePointAltitude(gad.Point{Lat: at.Lat, Lon: at.Lon}, at.H)}, frame)
	if !ok || math.Abs(pos.Lat-at.Lat) > gad.LatStep || math.Abs(pos.Lon-at.Lon) > gad.LonStep {
		t.Fatalf("GAD position %v", pos)
	}
	check("GAD", trp.PosVar, gad.LatStep, gad.LonStep, 1)
	t.Logf("GAD: sigma E %.3f m, N %.3f m, U %.3f m", math.Sqrt(trp.PosVar[0]), math.Sqrt(trp.PosVar[1]), math.Sqrt(trp.PosVar[2]))

	ha := nsap.HAPosition{Lat: gad.HALatCode(at.Lat), Lon: gad.HALonCode(at.Lon), Alt: gad.HAAltCode(at.H)}
	trp, pos, ok = TRPFrom("g/1", nsap.TRPInfo{ID: 1, HA: &ha}, frame)
	if !ok || math.Abs(pos.Lat-at.Lat) > gad.HALatStep || math.Abs(pos.Lon-at.Lon) > gad.HALonStep || pos.H != 25 {
		t.Fatalf("HA position %v", pos)
	}
	check("high accuracy", trp.PosVar, gad.HALatStep, gad.HALonStep, gad.HAAltStep)

	// a stated uncertainty adds its one sigma: 2D at 39.35 % confidence is
	// r / sqrt(-2 ln(1 - c)) = r
	ha.SemiMajor, ha.HConf = gad.HAUncertaintyCode(0.05), 39
	trp, _, _ = TRPFrom("g/1", nsap.TRPInfo{ID: 1, HA: &ha}, frame)
	r := gad.HAUncertainty(ha.SemiMajor)
	s := r / math.Sqrt(-2*math.Log(1-0.39))
	q := gad.HALatStep * n
	if d := trp.PosVar[1] - q*q/12 - s*s; math.Abs(d) > 1e-12 {
		t.Fatalf("uncertainty term off by %g", d)
	}
}

// A value that is not a number still encodes: the uncertainty as large as
// the IE allows.
func TestPointToNaN(t *testing.T) {
	p := PointTo(fusion.Point{Range: 100, Az: 0.2, Zen: 1.5, SigR: 0.1, SigVr: 0.1, SigAz: math.NaN(), SigZen: math.NaN(), Power: 10})
	if p.Uncertainty.Azimuth != 3600 || p.Uncertainty.Zenith != 3600 {
		t.Fatalf("uncertainty %+v", *p.Uncertainty)
	}
	if _, err := nsap.Encode(nsap.SensingReport{MeasurementID: 1, Results: nsap.Results{TRPs: []nsap.TRPMeasurement{{TRPID: 1,
		Time: nsap.TimeStamp{SCS: 1}, Ports: []nsap.PortPoints{{Points: []nsap.Point{p}}}}}}}); err != nil {
		t.Fatal(err)
	}
}
