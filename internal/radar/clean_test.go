// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package radar

import (
	"math"
	"math/cmplx"
	"math/rand/v2"
	"testing"

	"github.com/Shiva-Marshall/tossi-senf/internal/geo"
	"github.com/Shiva-Marshall/tossi-senf/internal/testvec"
)

// refUnit is the unit response the plain way: the pipeline of SenseMono
// applied to a synthesized target (the oracle of cleanMask.unit).
func refUnit(c Config, used [][]bool, norm []float64, nR, dD float64) [][]complex64 {
	return labUnit(c, used, norm, nR, dD)
}

// messyMask is a CPI's RE use as a loaded, TDD gNB gives it: slots with
// the full set, slots with a narrow allocation plus comb-4 reference
// signals, DMRS comb symbols, the uplink part of DDDSU and a dropped symbol.
func messyMask(c Config) ([][]bool, []float64) {
	o, nsc := c.Occasions, c.NSC
	used := make([][]bool, o)
	for l := range used {
		used[l] = make([]bool, nsc)
		slot, sym := (l/14)%5, l%14
		switch {
		case slot == 4 || (slot == 3 && sym >= 6): // uplink
		case sym == 2: // DMRS comb
			for k := 0; k < nsc; k += 2 {
				used[l][k] = true
			}
		case (l/14)%3 == 1: // narrow allocation and comb-4 elsewhere
			for k := range used[l] {
				used[l][k] = (k >= 100 && k < 388) || k%4 == 1
			}
		default:
			for k := range used[l] {
				used[l][k] = true
			}
		}
	}
	used[40] = make([]bool, nsc) // a dropped symbol
	w := Hann(nsc)
	wsum := 0.0
	for _, v := range w {
		wsum += v
	}
	norm := make([]float64, o)
	for l := range used {
		s := 0.0
		for k, u := range used[l] {
			if u {
				s += w[k]
			}
		}
		if s > 0.1*wsum {
			norm[l] = wsum / s
		}
	}
	return used, norm
}

// The fast unit response (symbol patterns and subcarrier classes) is the
// pipeline's, cell for cell.
func TestCleanUnitIsThePipeline(t *testing.T) {
	c := MonoBaseline()
	used, norm := messyMask(c)
	m := newCleanMask(c, used, norm, Hann(c.NSC))
	t.Logf("%d symbol patterns, %d subcarrier classes, %d pairs", len(m.pats), len(m.classPats), len(m.pairs))
	// the scale: a moving target's peak (a static one is removed, its
	// response is the residual of the static removal, near zero)
	var peak float64
	for _, row := range refUnit(c, used, norm, 30, 20) {
		for _, v := range row {
			peak = math.Max(peak, cmplx.Abs(complex128(v)))
		}
	}
	for _, tc := range [][2]float64{{19.44, -4.12}, {40.0, 0}, {7.3, 37.8}, {100.71, 1.4}} {
		got := m.unit(c, tc[0], m.rangeTransforms(tc[0]), tc[1])
		want := refUnit(c, used, norm, tc[0], tc[1])
		var worst float64
		for i := range want {
			for j := range want[i] {
				worst = math.Max(worst, cmplx.Abs(complex128(got[i][j]-want[i][j])))
			}
		}
		if worst > 1e-5*peak {
			t.Fatalf("target (%.2f, %.2f): worst difference %.2e of the peak", tc[0], tc[1], worst/peak)
		}
	}
}

// A strong target seen through a varying allocation (range sidelobes of
// the comb subcarriers) and TDD (Doppler copies) gives one detection, at
// the target, with successive cancellation; without it, more.
func TestSenseMonoCleanStrongTarget(t *testing.T) {
	g := GridMu(23.04e6, 1, 51)
	c := MonoBaseline()
	c.Occasions = 256
	c.NH, c.NV = 2, 2
	rng := rand.New(rand.NewPCG(5, 6))
	const pre = 3000
	x, _ := synthOFDM(g, pre, c.Occasions+28, rng)
	tdd(g, x, pre)
	combs(g, x, pre)
	trp := TRP{Orient: geo.Orientation{Bearing: 0}}
	pos := geo.Direction(5*deg, math.Pi/2-15*deg).Scale(95)
	vel := geo.Vec3{0, 9, 0}
	rx := monoScene(g, c, x, 65, 15, pos, vel, trp, rng) // 15 dB per sample: a close drone
	off := g.FindOffset(x)
	dets, err := c.SenseMono(g, x, rx, off, 0, trp)
	if err != nil {
		t.Fatal(err)
	}
	mid := pos.Add(vel.Scale(float64(pre+g.SymbolStart(c.Occasions/2)) / g.FS))
	_, _, tr := geo.Angles(mid)
	vr := mid.Dot(vel) / mid.Norm()
	for _, d := range dets {
		t.Logf("  R %.1f (%.1f) vr %.2f (%.2f) az %.1f SNR %.1f dB", d.Range, tr, d.Vr, vr, d.Az/deg, 10*math.Log10(d.SNR))
	}
	if len(dets) != 1 || math.Abs(dets[0].Range-tr) > 3 || math.Abs(dets[0].Vr-vr) > 0.5 {
		t.Fatalf("%d detections, want one at the target", len(dets))
	}
	c.CleanTargets = 0
	plain, _ := c.SenseMono(g, x, rx, off, 0, trp)
	t.Logf("without the cancellation: %d detections", len(plain))
}

// A slow target (its true peak next to the zero Doppler notch) is reported
// at its own velocity, not at a TDD copy 16 m/s away.
func TestSenseMonoCleanSlowTarget(t *testing.T) {
	g := GridMu(23.04e6, 1, 51)
	c := MonoBaseline()
	c.NH, c.NV = 2, 2
	rng := rand.New(rand.NewPCG(7, 8))
	const pre = 3000
	x, _ := synthOFDM(g, pre, c.Occasions+28, rng)
	tdd(g, x, pre)
	trp := TRP{Orient: geo.Orientation{Bearing: 0}}
	pos := geo.Direction(10*deg, math.Pi/2-20*deg).Scale(130)
	// crossing: radial velocity 3 m/s
	vel := geo.Vec3{9.5, 0, 0}.Add(pos.Scale(3 / pos.Norm()))
	rx := monoScene(g, c, x, 65, 5, pos, vel, trp, rng)
	off := g.FindOffset(x)
	dets, err := c.SenseMono(g, x, rx, off, 0, trp)
	if err != nil {
		t.Fatal(err)
	}
	mid := pos.Add(vel.Scale(float64(pre+g.SymbolStart(c.Occasions/2)) / g.FS))
	vr := mid.Dot(vel) / mid.Norm()
	_, _, tr := geo.Angles(mid)
	for _, d := range dets {
		t.Logf("  R %.1f (%.1f) vr %.2f (%.2f) SNR %.1f dB", d.Range, tr, d.Vr, vr, 10*math.Log10(d.SNR))
	}
	if len(dets) == 0 || math.Abs(dets[0].Range-tr) > 3 || math.Abs(dets[0].Vr-vr) > 1.1 {
		t.Fatalf("the slow target is not reported at its velocity")
	}
}

// combs gives the symbols of every third slot a narrow allocation with
// comb-4 subcarriers elsewhere (zeroing the other REs of the OFDM signal):
// what a loaded scheduler's varying allocation does to the used RE set.
func combs(g Grid, x []complex64, off int) {
	f := NewFFT3(g.N)
	buf := make([]complex128, g.N)
	for l := 0; ; l++ {
		s0 := off + g.SymbolStart(l)
		s1 := off + g.SymbolStart(l+1)
		if s1 > len(x) {
			return
		}
		if (l/14)%3 != 1 {
			continue
		}
		cp := s1 - s0 - g.N
		for i := range buf {
			buf[i] = complex128(x[s0+cp+i])
		}
		f.Forward(buf)
		for k := 0; k < g.NSC; k++ {
			if !((k >= 100 && k < 388) || k%4 == 1) {
				buf[((k-g.NSC/2)%g.N+g.N)%g.N] = 0
			}
		}
		f.Inverse(buf)
		for i := range buf {
			buf[i] /= complex(float64(g.N), 0)
		}
		for i := 0; i < g.N; i++ {
			x[s0+cp+i] = complex64(buf[i])
		}
		for i := 0; i < cp; i++ {
			x[s0+i] = complex64(buf[g.N-cp+i])
		}
	}
}

// TestCleanExactPositionExperiment: the strong target of
// TestSenseMonoCleanStrongTarget subtracted once with the interpolated and
// once with its true position; the largest residual cell away from it.
func TestCleanExactPositionExperiment(t *testing.T) {
	g := GridMu(23.04e6, 1, 51)
	c := MonoBaseline()
	c.Occasions = 256
	c.NH, c.NV = 2, 2
	rng := rand.New(rand.NewPCG(5, 6))
	const pre = 3000
	x, _ := synthOFDM(g, pre, c.Occasions+28, rng)
	tdd(g, x, pre)
	combs(g, x, pre)
	trp := TRP{Orient: geo.Orientation{Bearing: 0}}
	pos := geo.Direction(5*deg, math.Pi/2-15*deg).Scale(95)
	vel := geo.Vec3{0, 9, 0}
	rx := monoScene(g, c, x, 65, 15, pos, vel, trp, rng)
	mid := pos.Add(vel.Scale(float64(pre+g.SymbolStart(c.Occasions/2)) / g.FS))
	_, _, tr := geo.Angles(mid)
	vr := mid.Dot(vel) / mid.Norm()
	nr, _ := c.RangeBins()
	binR := geo.SpeedOfLight / (2 * float64(nr) * c.SCS())
	rTrue := tr / binR
	dTrue := -vr * 2 * float64(c.Occasions) * c.Trs() / c.Lambda()
	for _, exact := range []bool{false, true} {
		cube, used, norm := labCube(c, g, x, rx, pre)
		p := c.Doppler(cube)
		o := cube.O
		bn, bd, bv := 0, 0, 0.0
		for n := 3; n < len(p)-1; n++ {
			for d := range p[n] {
				if p[n][d] > bv && abs(d-o/2) > 1 {
					bn, bd, bv = n, d, p[n][d]
				}
			}
		}
		r := float64(bn) + interp(p[bn-1][bd], bv, p[bn+1][bd])
		d := float64(bd-o/2) + interp(p[bn][bd-1], bv, p[bn][bd+1])
		if exact {
			r, d = rTrue, dTrue
		}
		m := newCleanMask(c, used, norm, Hann(c.NSC))
		P := m.unit(c, r, m.rangeTransforms(r), d)
		a, _ := fitAll(cube.X, P)
		worst, wn, wd := 0.0, 0, 0
		for i := range p {
			for j := range p[i] {
				var s float64
				for u := range cube.X {
					v := complex128(cube.X[u][i][j]) - a[u]*complex128(P[i][j])
					s += real(v)*real(v) + imag(v)*imag(v)
				}
				if s > worst {
					worst, wn, wd = s, i, j
				}
			}
		}
		t.Logf("exact %v: position (%.3f, %.3f) (true %.3f, %.3f); largest residual %.1f dB re the peak at (%d, %d)",
			exact, r, d, rTrue, dTrue, 10*math.Log10(worst/bv), wn-bn, wd-bd)
	}
}

func BenchmarkCleanUnit(b *testing.B) {
	c := MonoBaseline()
	used, norm := messyMask(c)
	m := newCleanMask(c, used, norm, Hann(c.NSC))
	g := m.rangeTransforms(19.4)
	b.Run("rangeTransforms", func(b *testing.B) {
		for range b.N {
			m.rangeTransforms(19.4)
		}
	})
	b.Run("unit", func(b *testing.B) {
		for range b.N {
			m.unit(c, 19.4, g, -3.2)
		}
	})
}

// The independent oracle (tools/oracle/clean_vectors.py, numpy from the
// definition of the map): the unit response cell for cell, and the
// refinement and cancellation recovering two targets of known position and
// amplitudes from four noisy element maps.
func TestCleanOracle(t *testing.T) {
	type cplx struct{ Re, Im []float64 }
	var v struct {
		Nsc   int      `json:"nsc"`
		Oo    int      `json:"o"`
		Nr    int      `json:"nr"`
		Nmax  int      `json:"nmax"`
		Mask  []string `json:"mask"`
		Norm  []float64
		Units []struct {
			R, D float64
			Map  cplx
		}
		Targets []struct {
			R, D float64
			A    cplx
		}
		Maps     []cplx
		NoiseRms float64 `json:"noise_rms"`
	}
	testvec.Load(t, "clean", &v)
	c := MonoBaseline()
	c.Occasions, c.NSC = v.Oo, v.Nsc
	used := make([][]bool, v.Oo)
	for l, row := range v.Mask {
		used[l] = make([]bool, v.Nsc)
		for k := range row {
			used[l][k] = row[k] == '1'
		}
	}
	m := newCleanMask(c, used, v.Norm, Hann(v.Nsc))
	m.nr, m.nmax = v.Nr, v.Nmax
	at := func(x cplx, i, j int) complex128 { return complex(x.Re[i*v.Oo+j], x.Im[i*v.Oo+j]) }

	// the unit response
	for _, u := range v.Units {
		got := m.unit(c, u.R, m.rangeTransforms(u.R), u.D)
		var peak, worst float64
		for i := 0; i < v.Nmax; i++ {
			for j := 0; j < v.Oo; j++ {
				peak = math.Max(peak, cmplx.Abs(at(u.Map, i, j)))
				worst = math.Max(worst, cmplx.Abs(complex128(got[i][j])-at(u.Map, i, j)))
			}
		}
		if worst > 1e-5*peak {
			t.Fatalf("unit (%.2f, %.2f): worst difference %.2e of the peak against numpy", u.R, u.D, worst/peak)
		}
	}

	// refinement and cancellation of the two targets
	X := make([][][]complex64, len(v.Maps))
	for e, mp := range v.Maps {
		X[e] = make([][]complex64, v.Nmax)
		for i := range X[e] {
			X[e][i] = make([]complex64, v.Oo)
			for j := range X[e][i] {
				X[e][i][j] = complex64(at(mp, i, j))
			}
		}
	}
	starts := [][2]float64{{0.3, -0.3}, {-0.3, 0.3}}
	for ti, tg := range v.Targets {
		r, d, P, a := m.refine(c, X, tg.R+starts[ti][0], tg.D+starts[ti][1], 4)
		if math.Abs(r-tg.R) > 0.01 || math.Abs(d-tg.D) > 0.01 {
			t.Fatalf("target %d: refined to (%.4f, %.4f), true (%.2f, %.2f)", ti, r, d, tg.R, tg.D)
		}
		for e := range a {
			want := complex(tg.A.Re[e], tg.A.Im[e])
			if cmplx.Abs(a[e]-want) > 0.02*cmplx.Abs(want) {
				t.Fatalf("target %d element %d: amplitude %v, true %v", ti, e, a[e], want)
			}
		}
		for e := range X {
			for i := range X[e] {
				for j := range X[e][i] {
					X[e][i][j] -= complex64(a[e] * complex128(P[i][j]))
				}
			}
		}
		t.Logf("target %d: refined (%.4f, %.4f) from (%.2f, %.2f), true (%.2f, %.2f)", ti, r, d, tg.R+starts[ti][0], tg.D+starts[ti][1], tg.R, tg.D)
	}
	// what is left is the noise
	var res float64
	n := 0
	for e := range X {
		for i := range X[e] {
			for _, x := range X[e][i] {
				res += float64(real(x)*real(x) + imag(x)*imag(x))
				n++
			}
		}
	}
	// the noise passes the map as white noise of the same power times the
	// Doppler window's energy, which the oracle's maps hold already: compare
	// with the noise power added
	rms := math.Sqrt(res / float64(n))
	t.Logf("residual rms %.3g, noise rms %.3g", rms, v.NoiseRms)
	if rms > 1.5*v.NoiseRms {
		t.Fatalf("residual rms %.3g after cancelling both targets, noise %.3g", rms, v.NoiseRms)
	}
}
