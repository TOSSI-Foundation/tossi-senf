// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package fusion

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/mat"
	"github.com/TOSSI-Foundation/tossi-senf/internal/testvec"
)

type fusionVectors struct {
	Locate []struct {
		Origin, TRP    [3]float64
		Az, Zen, Range float64
		Pos            [3]float64 `json:"pos"`
		TrpPos         [3]float64 `json:"trpPos"`
	} `json:"locate"`
	Fuse []struct {
		Covs  [][][]float64 `json:"covs"`
		Pos   [][3]float64  `json:"pos"`
		Fused [3]float64    `json:"fused"`
		Cov   [][]float64   `json:"cov"`
	} `json:"fuse"`
	Velocity []struct {
		Target [3]float64   `json:"target"`
		TRPs   [][3]float64 `json:"trps"`
		Vr     []float64    `json:"vr"`
		Sig    []float64    `json:"sig"`
		V      [3]float64   `json:"v"`
		Cov    [][]float64  `json:"cov"`
		VDOP   float64      `json:"vdop"`
	} `json:"velocity"`
}

var identity = [3][3]float64{{1, 0, 0}, {0, 1, 0}, {0, 0, 1}}

func load(t *testing.T) fusionVectors {
	var v fusionVectors
	testvec.Load(t, "fusion", &v)
	return v
}

// Locate against PROJ: the point goes through geodetic coordinates in the
// oracle, so the TRP to working frame rotation is checked independently.
func TestLocateAgainstPROJ(t *testing.T) {
	for i, c := range load(t).Locate {
		work := geo.NewFrame(geo.Geodetic{Lat: c.Origin[0], Lon: c.Origin[1], H: c.Origin[2]})
		trp := NewTRP("t", work, geo.Geodetic{Lat: c.TRP[0], Lon: c.TRP[1], H: c.TRP[2]}, 0)
		if d := trp.Pos.Sub(geo.Vec3(c.TrpPos)).Norm(); d > 1e-6 {
			t.Fatalf("%d: TRP position off by %g m", i, d)
		}
		l := Locate(trp, Point{Range: c.Range, Az: c.Az, Zen: c.Zen, SigR: 1, SigAz: 0.01, SigZen: 0.01, Power: 1})
		if d := l.Pos.Sub(geo.Vec3(c.Pos)).Norm(); d > 1e-6 {
			t.Fatalf("%d: point off by %g m (range %g)", i, d, c.Range)
		}
	}
}

// The first order covariance of 4.1 against Monte Carlo, at accuracies where
// the linearization holds.
func TestLocateCovarianceMonteCarlo(t *testing.T) {
	r := rand.New(rand.NewPCG(11, 12))
	trp := TRP{Pos: geo.Vec3{0, 0, 25}, m: identity}
	p := Point{Range: 500, Az: 0.7, Zen: 1.2, SigR: 1.5, SigAz: 0.004, SigZen: 0.006, Power: 1}
	want := Locate(trp, p)
	const n = 400000
	var mean geo.Vec3
	samples := make([]geo.Vec3, n)
	for i := range samples {
		q := p
		q.Range += r.NormFloat64() * p.SigR
		q.Az += r.NormFloat64() * p.SigAz
		q.Zen += r.NormFloat64() * p.SigZen
		samples[i] = Locate(trp, q).Pos
		mean = mean.Add(samples[i].Scale(1.0 / n))
	}
	emp := mat.New(3, 3)
	for _, s := range samples {
		d := s.Sub(mean)
		for a := 0; a < 3; a++ {
			for b := 0; b < 3; b++ {
				emp.D[a*3+b] += d[a] * d[b] / (n - 1)
			}
		}
	}
	for k := range emp.D {
		scale := math.Sqrt(want.Cov.D[(k/3)*4] * want.Cov.D[(k%3)*4])
		if math.Abs(emp.D[k]-want.Cov.D[k]) > 0.02*scale {
			t.Fatalf("covariance element %d: Monte Carlo %g, first order %g", k, emp.D[k], want.Cov.D[k])
		}
	}
}

func TestFusedPositionAgainstNumpy(t *testing.T) {
	for i, c := range load(t).Fuse {
		trps := []TRP{}
		var members []Detection
		for k := range c.Pos {
			trps = append(trps, TRP{m: identity})
			members = append(members, Detection{TRP: k, Pos: geo.Vec3(c.Pos[k]), Cov: mat.FromRows(c.Covs[k]...), SigVr: 1, Power: 1})
		}
		g, err := Fuse(trps, members, DefaultParams, nil, nil)
		if err != nil {
			t.Fatalf("%d: %v", i, err)
		}
		if d := g.Pos.Sub(geo.Vec3(c.Fused)).Norm(); d > 1e-8*math.Max(1, geo.Vec3(c.Fused).Norm()) {
			t.Fatalf("%d: fused %v, numpy %v", i, g.Pos, c.Fused)
		}
		w := mat.FromRows(c.Cov...)
		for k := range w.D {
			if math.Abs(g.Cov.D[k]-w.D[k]) > 1e-9*math.Max(1, math.Abs(w.D[k])) {
				t.Fatalf("%d: covariance %v, numpy %v", i, g.Cov.D, w.D)
			}
		}
	}
}

func TestVelocityAgainstNumpy(t *testing.T) {
	p := DefaultParams
	p.MaxVDOP, p.MaxSpeed, p.ResidualP = 1e9, 1e9, 1-1e-12
	for i, c := range load(t).Velocity {
		var trps []TRP
		var members []Detection
		for k, tp := range c.TRPs {
			trps = append(trps, TRP{Pos: geo.Vec3(tp), m: identity})
			members = append(members, Detection{TRP: k, Vr: c.Vr[k], SigVr: c.Sig[k]})
		}
		v, cv := velocity(trps, members, geo.Vec3(c.Target), p, nil)
		if v == nil {
			t.Fatalf("%d: no velocity (vdop %g)", i, c.VDOP)
		}
		if d := v.Sub(geo.Vec3(c.V)).Norm(); d > 1e-8*math.Max(1, geo.Vec3(c.V).Norm()) {
			t.Fatalf("%d: v %v, numpy %v", i, *v, c.V)
		}
		w := mat.FromRows(c.Cov...)
		for k := range w.D {
			if math.Abs(cv.D[k]-w.D[k]) > 1e-8*math.Max(1, math.Abs(w.D[k])) {
				t.Fatalf("%d: velocity covariance", i)
			}
		}
	}
}

// Noise free data must be reproduced exactly, including aliased radial
// velocities unwrapped with a reference velocity.
func TestVelocityExactAndUnwrap(t *testing.T) {
	r := rand.New(rand.NewPCG(13, 14))
	const period = 37.47
	for i := 0; i < 2000; i++ {
		target := geo.Vec3{r.Float64()*600 - 300, r.Float64()*600 - 300, 30 + r.Float64()*270}
		// horizontal speed up to 50 m/s (180 km/h, TR 38.765 Annex A)
		sp, hd := 50*math.Sqrt(r.Float64()), 2*math.Pi*r.Float64()
		v := geo.Vec3{sp * math.Cos(hd), sp * math.Sin(hd), r.Float64()*4 - 2}
		var trps []TRP
		var members []Detection
		for k := 0; k < 4; k++ {
			a := 2 * math.Pi * (float64(k) + r.Float64()*0.5) / 4
			tp := geo.Vec3{700 * math.Cos(a), 700 * math.Sin(a), 25}
			trps = append(trps, TRP{Pos: tp, m: identity, Period: period})
			u := target.Sub(tp)
			u = u.Scale(1 / u.Norm())
			vr := u.Dot(v)
			members = append(members, Detection{TRP: k, Vr: vr - period*math.Round(vr/period), SigVr: 0.3})
		}
		// a reference within a quarter period of the truth along every LOS
		ref := v.Add(geo.Vec3{r.Float64()*6 - 3, r.Float64()*6 - 3, 0})
		got, _ := velocity(trps, members, target, DefaultParams, &ref)
		// low targets seen from 25 m masts have nearly horizontal lines of
		// sight: vertical velocity is not observable and must be refused
		if vdop(trps, target) > DefaultParams.MaxVDOP {
			if got != nil {
				t.Fatalf("%d: velocity reported with VDOP %g", i, vdop(trps, target))
			}
			continue
		}
		if got == nil || got.Sub(v).Norm() > 1e-6 {
			t.Fatalf("%d: unwrap failed: %v, truth %v", i, got, v)
		}
	}
}

func vdop(trps []TRP, target geo.Vec3) float64 {
	h := mat.New(len(trps), 3)
	for i, tp := range trps {
		u := target.Sub(tp.Pos)
		u = u.Scale(1 / u.Norm())
		for k := 0; k < 3; k++ {
			h.Set(i, k, u[k])
		}
	}
	c, err := mat.Cholesky(mat.Mul(h.T(), h))
	if err != nil {
		return math.Inf(1)
	}
	return math.Sqrt(mat.Trace(c.Inverse()))
}

// Without a reference, an aliased member must not produce a velocity when
// four TRPs make the residual test possible.
func TestAliasRejected(t *testing.T) {
	trps := []TRP{
		{Pos: geo.Vec3{700, 0, 25}, m: identity, Period: 37.47},
		{Pos: geo.Vec3{0, 700, 25}, m: identity, Period: 37.47},
		{Pos: geo.Vec3{-700, 0, 25}, m: identity, Period: 37.47},
		{Pos: geo.Vec3{0, -700, 25}, m: identity, Period: 37.47},
	}
	target, v := geo.Vec3{50, 80, 150}, geo.Vec3{30, -20, 0}
	var members []Detection
	for k, tp := range trps {
		u := target.Sub(tp.Pos)
		u = u.Scale(1 / u.Norm())
		members = append(members, Detection{TRP: k, Vr: u.Dot(v), SigVr: 0.3})
	}
	if got, _ := velocity(trps, members, target, DefaultParams, nil); got == nil || got.Sub(v).Norm() > 1e-9 {
		t.Fatalf("clean case: %v", got)
	}
	members[2].Vr -= 37.47 // one TRP reports the aliased value
	if got, _ := velocity(trps, members, target, DefaultParams, nil); got != nil {
		t.Fatalf("aliased member accepted: %v", *got)
	}
}

func TestAssociateAndVote(t *testing.T) {
	cov := mat.Diag(4, 4, 4)
	dets := []Detection{
		{TRP: 0, Pos: geo.Vec3{0, 0, 100}, Cov: cov, Power: 10, SigVr: 1},
		{TRP: 1, Pos: geo.Vec3{5, 0, 100}, Cov: cov, Power: 9, SigVr: 1},
		{TRP: 1, Pos: geo.Vec3{3, 1, 100}, Cov: cov, Power: 2, SigVr: 1}, // same TRP: must not join the first group
		{TRP: 2, Pos: geo.Vec3{300, 0, 100}, Cov: cov, Power: 5, SigVr: 1},
	}
	groups := Associate(dets, 20)
	if len(groups) != 3 || len(groups[0]) != 2 || len(groups[1]) != 1 || len(groups[2]) != 1 {
		t.Fatalf("groups %+v", groups)
	}
	trps := []TRP{{m: identity}, {m: identity}, {m: identity}}
	g0, err0 := Fuse(trps, groups[0], DefaultParams, nil, nil)
	g2, err2 := Fuse(trps, groups[2], DefaultParams, nil, nil)
	if err0 != nil || err2 != nil {
		t.Fatal(err0, err2)
	}
	if !g0.Candidate || g2.Candidate {
		t.Fatalf("votes: %v %v", g0.Candidate, g2.Candidate)
	}
	// covered by a single TRP: one vote is enough
	g2, err2 = Fuse(trps, groups[2], DefaultParams, func(geo.Vec3) int { return 1 }, nil)
	if err2 != nil {
		t.Fatal(err2)
	}
	if !g2.Candidate {
		t.Fatal("single coverage vote")
	}
	// the fused point lies between the two members
	if math.Abs(g0.Pos[0]-2.5) > 1e-9 {
		t.Fatalf("fused %v", g0.Pos)
	}
}

func TestDetectClustersPerTRP(t *testing.T) {
	trps := []TRP{{Pos: geo.Vec3{0, 0, 25}, m: identity}, {Pos: geo.Vec3{1000, 0, 25}, m: identity}}
	sig := Point{SigR: 1, SigAz: 0.005, SigZen: 0.005, SigVr: 0.5}
	mk := func(trp int, rng, az, zen, vr, pw float64) Point {
		p := sig
		p.TRP, p.Range, p.Az, p.Zen, p.Vr, p.Power = trp, rng, az, zen, vr, pw
		return p
	}
	pts := []Point{
		mk(0, 400, 1, 1.3, 10, 1), mk(0, 401.5, 1.002, 1.3, 10.3, 0.5), // two paths of one object
		mk(0, 400, 1, 1.3, -10, 1), // same place, other Doppler: another object
		mk(1, 600, 2, 1.4, 3, 1),
	}
	d := Detect(trps, pts, DefaultParams)
	if len(d) != 3 || d[0].N != 2 || d[1].N != 1 || d[2].TRP != 1 {
		t.Fatalf("detections %+v", d)
	}
}

// The TRP position variance adds M diag(PosVar) M' to the point covariance
// (docs/senf-math.md 4.1).
func TestLocateTRPPositionVariance(t *testing.T) {
	work := geo.NewFrame(geo.Geodetic{Lat: 48.1, Lon: 11.6})
	trp := NewTRP("a", work, geo.Geodetic{Lat: 48.11, Lon: 11.62, H: 25}, 0)
	p := Point{Range: 400, Az: 0.7, Zen: 1.3, SigR: 0.1, SigAz: 0.002, SigZen: 0.003}
	base := Locate(trp, p).Cov
	trp.PosVar = geo.Vec3{0.25, 0.16, 0.09}
	got := Locate(trp, p).Cov
	// with the TRP 1.6 km away the frames differ by about 0.25 mrad: the
	// added part is diag(PosVar) to within that rotation
	for i := 0; i < 3; i++ {
		for j := 0; j < 3; j++ {
			want := 0.0
			if i == j {
				want = trp.PosVar[i]
			}
			if d := got.At(i, j) - base.At(i, j) - want; math.Abs(d) > 1e-3*0.25 {
				t.Fatalf("added covariance (%d,%d) off by %g", i, j, d)
			}
		}
	}
}
