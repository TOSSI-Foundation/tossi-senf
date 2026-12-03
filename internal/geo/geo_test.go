// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package geo

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/TOSSI-Foundation/tossi-senf/internal/testvec"
)

type geoVectors struct {
	Geodetic []struct {
		Lat, Lon, H float64
		ECEF        [3]float64 `json:"ecef"`
	} `json:"geodetic"`
	Frames []struct {
		Origin [3]float64 `json:"origin"`
		Points []struct {
			Lat, Lon, H float64
			ENU         [3]float64 `json:"enu"`
		} `json:"points"`
	} `json:"frames"`
	Rotations []struct {
		Alpha, Beta, Gamma float64
		R                  [3][3]float64 `json:"r"`
	} `json:"rotations"`
}

func load(t *testing.T) geoVectors {
	var v geoVectors
	testvec.Load(t, "geo", &v)
	if len(v.Geodetic) == 0 || len(v.Frames) == 0 || len(v.Rotations) == 0 {
		t.Fatal("empty vectors")
	}
	return v
}

// metresPerDegree is used to turn angle differences into a distance bound.
const metresPerDegree = 111320.0

func TestECEFAgainstPROJ(t *testing.T) {
	for i, c := range load(t).Geodetic {
		g := Geodetic{c.Lat, c.Lon, c.H}
		x := g.ToECEF()
		if d := x.Sub(Vec3(c.ECEF)).Norm(); d > 1e-6 {
			t.Fatalf("%d %+v: ECEF off by %g m", i, g, d)
		}
		back := FromECEF(Vec3(c.ECEF))
		if math.Abs(back.Lat-c.Lat)*metresPerDegree > 1e-4 || math.Abs(back.H-c.H) > 1e-4 {
			t.Fatalf("%d: reverse %+v, want %+v", i, back, g)
		}
		if math.Abs(c.Lat) < 89.999 {
			dl := math.Remainder(back.Lon-c.Lon, 360)
			if math.Abs(dl)*metresPerDegree*math.Cos(c.Lat*deg) > 1e-4 {
				t.Fatalf("%d: longitude %g, want %g", i, back.Lon, c.Lon)
			}
		}
	}
}

func TestENUAgainstPROJ(t *testing.T) {
	for i, f := range load(t).Frames {
		fr := NewFrame(Geodetic{f.Origin[0], f.Origin[1], f.Origin[2]})
		for j, p := range f.Points {
			g := Geodetic{p.Lat, p.Lon, p.H}
			e := fr.GeodeticToENU(g)
			if d := e.Sub(Vec3(p.ENU)).Norm(); d > 1e-6 {
				t.Fatalf("frame %d point %d: ENU %v, PROJ %v (%g m)", i, j, e, p.ENU, d)
			}
			back := fr.ENUToGeodetic(Vec3(p.ENU))
			if math.Abs(back.Lat-p.Lat)*metresPerDegree > 1e-4 || math.Abs(back.H-p.H) > 1e-4 {
				t.Fatalf("frame %d point %d: back %+v, want %+v", i, j, back, g)
			}
		}
	}
}

// Bowring with one refinement must hold 1 mm over the documented height
// range (docs/senf-math.md 1.3); checked on a dense random set as well.
func TestReverseAccuracyDense(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	worst := 0.0
	for i := 0; i < 200000; i++ {
		g := Geodetic{r.Float64()*180 - 90, r.Float64()*360 - 180, r.Float64()*21000 - 1000}
		back := FromECEF(g.ToECEF())
		d := back.ToECEF().Sub(g.ToECEF()).Norm()
		worst = math.Max(worst, d)
	}
	if worst > 1e-3 {
		t.Fatalf("worst round trip error %g m", worst)
	}
	t.Logf("worst round trip error %.3g m", worst)
}

func TestOrientationAgainstScipy(t *testing.T) {
	for i, c := range load(t).Rotations {
		m := Orientation{c.Alpha, c.Beta, c.Gamma}.Matrix()
		for a := 0; a < 3; a++ {
			for b := 0; b < 3; b++ {
				if math.Abs(m[a][b]-c.R[a][b]) > 1e-14 {
					t.Fatalf("%d: R[%d][%d] = %g, scipy %g", i, a, b, m[a][b], c.R[a][b])
				}
			}
		}
	}
}

func near(a, b Vec3, tol float64) bool { return a.Sub(b).Norm() < tol }

// Conventions of docs/senf-math.md 1.5 and 1.6.
func TestDirectionConventions(t *testing.T) {
	cases := []struct {
		az, zen float64
		want    Vec3
	}{
		{0, 90, Vec3{0, 1, 0}},   // North
		{90, 90, Vec3{-1, 0, 0}}, // counter clockwise from North: West
		{180, 90, Vec3{0, -1, 0}},
		{270, 90, Vec3{1, 0, 0}}, // East
		{0, 0, Vec3{0, 0, 1}},    // straight up
		{0, 180, Vec3{0, 0, -1}},
	}
	for _, c := range cases {
		u := Direction(c.az*deg, c.zen*deg)
		if !near(u, c.want, 1e-15) {
			t.Fatalf("Direction(%g, %g) = %v, want %v", c.az, c.zen, u, c.want)
		}
		// identity orientation: LCS equals GCS, so the same angles agree
		if l := (Orientation{}).LCSToENU(c.az*deg, c.zen*deg); !near(l, c.want, 1e-15) {
			t.Fatalf("LCSToENU(%g, %g) = %v, want %v", c.az, c.zen, l, c.want)
		}
	}
	// bearing alone turns the azimuth by alpha
	o := Orientation{Bearing: 30 * deg}
	if l, d := o.LCSToENU(10*deg, 80*deg), Direction(40*deg, 80*deg); !near(l, d, 1e-15) {
		t.Fatalf("bearing: %v, want %v", l, d)
	}
	// 90 degree downtilt points the LCS boresight (x) straight down
	if l := (Orientation{Downtilt: 90 * deg}).LCSToENU(0, 90*deg); !near(l, Vec3{0, 0, -1}, 1e-15) {
		t.Fatalf("downtilt: %v", l)
	}
}

func TestAnglesRoundTrip(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	for i := 0; i < 100000; i++ {
		az, zen := r.Float64()*2*math.Pi, r.Float64()*math.Pi
		rng := 1 + r.Float64()*5000
		a, z, l := Angles(Direction(az, zen).Scale(rng))
		if math.Abs(l-rng) > 1e-9*rng || math.Abs(z-zen) > 1e-9 {
			t.Fatalf("range or zenith: %g %g, want %g %g", l, z, rng, zen)
		}
		// azimuth is undefined straight up or down
		if math.Sin(zen) > 1e-6 && math.Abs(math.Remainder(a-az, 2*math.Pi)) > 1e-7 {
			t.Fatalf("azimuth %g, want %g (zen %g)", a, az, zen)
		}
		if a < 0 || a >= 2*math.Pi {
			t.Fatalf("azimuth %g out of [0, 2pi)", a)
		}
	}
}

func TestDirectionDerivatives(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	const h = 1e-6
	for i := 0; i < 10000; i++ {
		az, zen := r.Float64()*2*math.Pi, r.Float64()*math.Pi
		da, dz := DirectionDerivatives(az, zen)
		na := Direction(az+h, zen).Sub(Direction(az-h, zen)).Scale(1 / (2 * h))
		nz := Direction(az, zen+h).Sub(Direction(az, zen-h)).Scale(1 / (2 * h))
		if !near(da, na, 1e-8) || !near(dz, nz, 1e-8) {
			t.Fatalf("derivatives at (%g, %g): %v %v, numeric %v %v", az, zen, da, dz, na, nz)
		}
	}
}

func TestFrameRotationIsOrthonormal(t *testing.T) {
	f := NewFrame(Geodetic{48.1, 11.6, 520})
	for _, e := range []Vec3{{1, 0, 0}, {0, 1, 0}, {0, 0, 1}, {3, -4, 12}} {
		if d := f.Rotate(f.Unrotate(e)); !near(d, e, 1e-12) {
			t.Fatalf("rotate(unrotate(%v)) = %v", e, d)
		}
		if math.Abs(f.Unrotate(e).Norm()-e.Norm()) > 1e-12 {
			t.Fatal("rotation changes length")
		}
	}
}
