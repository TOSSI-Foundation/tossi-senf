// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package gad

import (
	"encoding/hex"
	"errors"
	"math"
	"testing"

	"github.com/TOSSI-Foundation/tossi-senf/internal/testvec"
)

type gadCase struct {
	Kind string `json:"kind"`
	In   struct {
		Lat, Lon, Alt         float64
		SemiMajor, SemiMinor  float64
		Orientation, Vertical float64
		Confidence            int
		Points                [][2]float64
		VE                    float64 `json:"vE"`
		VN                    float64 `json:"vN"`
		VU                    float64 `json:"vU"`
		HUnc                  float64 `json:"hUnc"`
		VUnc                  float64 `json:"vUnc"`
	} `json:"in"`
	Hex string `json:"hex"`
}

func TestEncodingsAgainstOracle(t *testing.T) {
	var cases []gadCase
	testvec.Load(t, "gad", &cases)
	if len(cases) == 0 {
		t.Fatal("no vectors")
	}
	for k, c := range cases {
		in := c.In
		p := Point{in.Lat, in.Lon}
		var got []byte
		var err error
		switch c.Kind {
		case "point":
			got = EncodePoint(p)
		case "pointAlt":
			got = EncodePointAltitude(p, in.Alt)
		case "pointAltEllipsoid":
			got, err = EncodePointAltitudeEllipsoid(p, in.Alt, Ellipsoid{in.SemiMajor, in.SemiMinor, in.Orientation, in.Vertical, in.Confidence})
		case "polygon":
			pts := make([]Point, len(in.Points))
			for i, q := range in.Points {
				pts[i] = Point{q[0], q[1]}
			}
			got, err = EncodePolygon(pts)
		case "velH":
			got = EncodeVelocity(in.VE, in.VN, in.VU, false, -1, -1, false)
		case "velHV":
			got = EncodeVelocity(in.VE, in.VN, in.VU, true, -1, -1, false)
		case "velHU":
			got = EncodeVelocity(in.VE, in.VN, in.VU, false, in.HUnc, -1, true)
		case "velHVU":
			got = EncodeVelocity(in.VE, in.VN, in.VU, true, in.HUnc, in.VUnc, true)
		default:
			t.Fatalf("unknown kind %s", c.Kind)
		}
		if err != nil {
			t.Fatalf("case %d %s: %v", k, c.Kind, err)
		}
		if h := hex.EncodeToString(got); h != c.Hex {
			t.Fatalf("case %d %s: %s, oracle %s (input %+v)", k, c.Kind, h, c.Hex, in)
		}
		checkDecode(t, k, c, got)
	}
}

// checkDecode reads the oracle bytes back and compares with the input,
// within the quantization of TS 23.032.
func checkDecode(t *testing.T, k int, c gadCase, b []byte) {
	t.Helper()
	const cell = 360.0 / (1 << 24) // longitude step, latitude step is half
	in := c.In
	if c.Kind[:3] == "vel" {
		v, err := DecodeVelocity(b)
		if err != nil {
			t.Fatalf("case %d: %v", k, err)
		}
		if math.Abs(v.HSpeed-3.6*math.Hypot(in.VE, in.VN)) > 0.5+1e-9 {
			t.Fatalf("case %d: speed %g", k, v.HSpeed)
		}
		if v.HasVertical && math.Abs(v.VSpeed-math.Round(3.6*in.VU)) > 1 {
			t.Fatalf("case %d: vertical %g for %g m/s", k, v.VSpeed, in.VU)
		}
		return
	}
	s, err := Decode(b)
	if err != nil {
		t.Fatalf("case %d: %v", k, err)
	}
	if c.Kind == "polygon" {
		for i, q := range in.Points {
			if math.Abs(s.Polygon[i].Lat-q[0]) > cell || math.Abs(s.Polygon[i].Lon-q[1]) > cell {
				t.Fatalf("case %d: polygon point %d %+v vs %v", k, i, s.Polygon[i], q)
			}
		}
		return
	}
	if math.Abs(s.Point.Lat-in.Lat) > cell || math.Abs(s.Point.Lon-in.Lon) > cell {
		t.Fatalf("case %d: point %+v vs %g %g", k, s.Point, in.Lat, in.Lon)
	}
	if c.Kind != "point" && math.Abs(s.Altitude-in.Alt) >= 1 {
		t.Fatalf("case %d: altitude %g vs %g", k, s.Altitude, in.Alt)
	}
	if c.Kind == "pointAltEllipsoid" {
		// the coded uncertainty never understates the input
		if s.SemiMajor < in.SemiMajor-1e-9 || s.SemiMinor < in.SemiMinor-1e-9 || s.UncAltitude < in.Vertical-1e-9 {
			if s.KMajor < 127 && s.KAltitude < 127 {
				t.Fatalf("case %d: uncertainty understated %+v vs %+v", k, s, in)
			}
		}
		if s.Orientation != math.Floor(in.Orientation) || s.Confidence != in.Confidence {
			t.Fatalf("case %d: orientation/confidence %g %d", k, s.Orientation, s.Confidence)
		}
	}
}

// TS 23.032 v18.3.0 tables 1 and 2 example values, as printed (rounded).
func TestUncertaintyTables(t *testing.T) {
	// value as printed and half a unit of its last printed digit
	horizontal := map[int][2]float64{
		0: {0, 0.05}, 1: {1, 0.5}, 2: {2.1, 0.05}, 20: {57.3, 0.05},
		40: {443, 0.5}, 60: {3000, 500}, 80: {20000, 500}, 100: {138000, 500}, 120: {927000, 500},
		127: {1800000, 50000},
	}
	for k, w := range horizontal {
		if h := Uncertainty(k); math.Abs(h-w[0]) > w[1] {
			t.Fatalf("horizontal K=%d: %g, table %g", k, h, w[0])
		}
	}
	vertical := map[int]float64{
		0: 0, 1: 1.13, 2: 2.28, 20: 28.7, 40: 75.8, 60: 153.0, 80: 279.4,
		100: 486.6, 120: 826.1, 127: 990.5,
	}
	for k, want := range vertical {
		if v := AltitudeUncertainty(k); math.Abs(v-want) > 0.051 {
			t.Fatalf("altitude K=%d: %g, table %g", k, v, want)
		}
	}
	// the smallest covering code
	for k := 1; k < 127; k++ {
		r := Uncertainty(k)
		if UncertaintyCode(r) != k || UncertaintyCode(r*(1+1e-9)) != k+1 || UncertaintyCode(r*(1-1e-9)) != k {
			t.Fatalf("code around K=%d", k)
		}
	}
}

func TestRejects(t *testing.T) {
	if _, err := EncodePolygon(make([]Point, 2)); err == nil {
		t.Fatal("2 point polygon accepted")
	}
	if _, err := EncodePolygon(make([]Point, 16)); err == nil {
		t.Fatal("16 point polygon accepted")
	}
	for _, b := range [][]byte{nil, {0x00}, {0x50}, {0x53, 0, 0, 0}, {0xf0, 0, 0, 0, 0, 0, 0}} {
		if _, err := Decode(b); err == nil {
			t.Fatalf("decoded %x", b)
		}
	}
	if _, err := DecodeVelocity([]byte{0x40, 0, 0, 0}); err == nil {
		t.Fatal("velocity type 4 accepted")
	}
}

func FuzzDecode(f *testing.F) {
	f.Add([]byte{0x00, 0x4a, 0xaa, 0xaa, 0x09, 0x87, 0x65})
	f.Fuzz(func(t *testing.T, b []byte) {
		// any input either decodes or is rejected with ErrShape, never panics
		if _, err := Decode(b); err != nil && !errors.Is(err, ErrShape) {
			t.Fatal(err)
		}
		if _, err := DecodeVelocity(b); err != nil && !errors.Is(err, ErrShape) {
			t.Fatal(err)
		}
	})
}

// High accuracy coding worked by hand from TS 23.032 6.1a, 6.2a and 6.3a.
func TestHighAccuracy(t *testing.T) {
	// 48.1 * 2^31 / 90 = 1147710705.2..., floored
	if n := HALatCode(48.1); n != 1147710705 {
		t.Fatalf("lat code %d", n)
	}
	// -11.6 * 2^31 / 180 = -138393390.6..., floored to -138393391
	if n := HALonCode(-11.6); n != -138393391 {
		t.Fatalf("lon code %d", n)
	}
	if HALatCode(90) != math.MaxInt32 || HALatCode(-90) != math.MinInt32 || HALonCode(180) != math.MaxInt32 {
		t.Fatal("range ends")
	}
	// a = N 2^-7: -500 m and 10000 m are the ends of -64000..1280000
	if HAAltCode(-500) != -64000 || HAAltCode(10000) != 1280000 || HAAltCode(25) != 3200 || HAAltCode(1e6) != 1280000 {
		t.Fatal("altitude codes")
	}
	if HAAlt(3200) != 25 {
		t.Fatal("altitude decode")
	}
	// decoding gives the centre of the step, within half a step of the value
	for _, v := range []float64{48.1, -33.8688, 0, 89.9999999} {
		if d := math.Abs(HALat(HALatCode(v)) - v); d > HALatStep/2+1e-15 {
			t.Fatalf("lat %g: off by %g", v, d)
		}
		if d := math.Abs(HALon(HALonCode(v*2)) - v*2); d > HALonStep/2+1e-15 {
			t.Fatalf("lon %g: off by %g", v*2, d)
		}
	}
	// table 6.2a-1: K = 1 is 0.006 m; C ((1 + x)^K - 1), C = 0.3, x = 0.02
	if math.Abs(HAUncertainty(1)-0.006) > 1e-15 || HAUncertainty(0) != 0 || HAUncertaintyCode(0.006) != 1 ||
		math.Abs(HAUncertainty(255)-46.49129) > 1e-4 {
		t.Fatalf("uncertainty: %g %g", HAUncertainty(1), HAUncertainty(255))
	}
}
