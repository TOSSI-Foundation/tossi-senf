// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package expose

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/mat"
	"github.com/TOSSI-Foundation/tossi-senf/internal/track"
)

// randomState returns a state about 2 km from the frame origin with a
// random covariance.
func randomState(r *rand.Rand) track.State {
	g := mat.New(6, 6)
	for i := range g.D {
		g.D[i] = r.NormFloat64()
	}
	p := mat.Add(mat.Mul(g, g.T()), mat.Scale(0.1, mat.Identity(6)))
	p = mat.Scale(4, p)
	x := mat.Col(r.Float64()*4000-2000, r.Float64()*4000-2000, 25+r.Float64()*275, r.NormFloat64()*20, r.NormFloat64()*20, r.NormFloat64())
	return track.State{X: x, P: p}
}

// The reported ellipse and vertical interval must hold the requested share
// of the truth, drawn from the state's distribution and taken through the
// geodetic conversion: checks the k factors, the eigen decomposition and the
// clockwise from North convention together.
func TestCoverageMonteCarlo(t *testing.T) {
	r := rand.New(rand.NewPCG(31, 32))
	work := geo.NewFrame(geo.Geodetic{Lat: 48.1, Lon: 11.6})
	for _, c := range []float64{0.68, 0.9, 0.95} {
		for k := 0; k < 5; k++ {
			s := randomState(r)
			l := ToLocal(work, s)
			loc := Location(l, c)
			ch, err := mat.Cholesky(s.P.Block(0, 0, 3, 3))
			if err != nil {
				t.Fatal(err)
			}
			obj := geo.NewFrame(geo.Geodetic{Lat: loc.Point.Lat, Lon: loc.Point.Lon, H: *loc.Altitude})
			a, b := loc.UncertaintyEllipse.SemiMajor, loc.UncertaintyEllipse.SemiMinor
			o := float64(loc.UncertaintyEllipse.OrientationMajor) / deg
			ux, uy := math.Sin(o), math.Cos(o) // major axis in (E, N)
			const n = 200000
			inH, inV := 0, 0
			for i := 0; i < n; i++ {
				z := mat.Col(r.NormFloat64(), r.NormFloat64(), r.NormFloat64())
				d := mat.Mul(ch.L, z)
				p := s.Position().Add(geo.Vec3{d.D[0], d.D[1], d.D[2]})
				e := obj.GeodeticToENU(work.ENUToGeodetic(p))
				sMaj, sMin := e[0]*ux+e[1]*uy, e[0]*uy-e[1]*ux
				if sMaj*sMaj/(a*a)+sMin*sMin/(b*b) <= 1 {
					inH++
				}
				if math.Abs(e[2]) <= *loc.UncertaintyAltitude {
					inV++
				}
			}
			// the orientation is rounded to whole degrees: allow 1 %
			if got := float64(inH) / n; math.Abs(got-c) > 0.01 {
				t.Fatalf("c=%g: horizontal coverage %g", c, got)
			}
			if got := float64(inV) / n; math.Abs(got-c) > 0.005 {
				t.Fatalf("c=%g: vertical coverage %g", c, got)
			}
		}
	}
}

func TestVelocityConventions(t *testing.T) {
	work := geo.NewFrame(geo.Geodetic{Lat: 48.1, Lon: 11.6})
	cases := []struct {
		v       geo.Vec3
		bearing int
		dir     string
	}{
		{geo.Vec3{0, 10, 1}, 0, "UPWARD"},      // North
		{geo.Vec3{10, 0, -1}, 90, "DOWNWARD"},  // East
		{geo.Vec3{0, -10, 0}, 180, "UPWARD"},   // South
		{geo.Vec3{-10, 0, 0}, 270, "UPWARD"},   // West
		{geo.Vec3{-0.001, 10, 0}, 0, "UPWARD"}, // just West of North rounds to 0, not 360
	}
	for _, c := range cases {
		s := track.State{X: mat.Col(0, 0, 100, c.v[0], c.v[1], c.v[2]), P: mat.Identity(6)}
		v := Velocity(ToLocal(work, s), 0.68)
		if v.Bearing != c.bearing || string(v.VDirection) != c.dir {
			t.Fatalf("%v: bearing %d %s", c.v, v.Bearing, v.VDirection)
		}
		if math.Abs(v.HSpeed-3.6*math.Hypot(c.v[0], c.v[1])) > 1e-6 || math.Abs(*v.VSpeed-3.6*math.Abs(c.v[2])) > 1e-6 {
			t.Fatalf("%v: speeds %g %g", c.v, v.HSpeed, *v.VSpeed)
		}
	}
}

func TestEllipseKnownCase(t *testing.T) {
	// 10 m along East, 2 m along North: major axis East = 90 deg from North
	maj, minr, o := Ellipse(mat.Diag(100, 4), 0.3934693402873666) // c with k = 1
	if math.Abs(maj-10) > 1e-9 || math.Abs(minr-2) > 1e-9 || math.Abs(o-90) > 1e-9 {
		t.Fatalf("%g %g %g", maj, minr, o)
	}
	_, _, o = Ellipse(mat.Diag(4, 100), 0.5)
	if math.Abs(o) > 1e-9 && math.Abs(o-180) > 1e-9 {
		t.Fatalf("north: %g", o)
	}
}
