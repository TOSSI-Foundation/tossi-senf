// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package radar

import (
	"math"
	"math/cmplx"
	"math/rand/v2"
	"testing"

	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/testvec"
)

func TestFFT3AgainstNumpy(t *testing.T) {
	var v struct {
		FFT3 []struct {
			N                      int
			XR, XI, FR, FI, IR, II []float64
		} `json:"fft3"`
	}
	testvec.Load(t, "radar", &v)
	for _, c := range v.FFT3 {
		f := NewFFT3(c.N)
		x := make([]complex128, c.N)
		for i := range x {
			x[i] = complex(c.XR[i], c.XI[i])
		}
		y := append([]complex128(nil), x...)
		f.Forward(y)
		z := append([]complex128(nil), x...)
		f.Inverse(z)
		for i := range x {
			tol := 1e-12 * float64(c.N)
			if cmplx.Abs(y[i]-complex(c.FR[i], c.FI[i])) > tol || cmplx.Abs(z[i]-complex(c.IR[i], c.II[i])) > tol {
				t.Fatalf("n %d bin %d differs from numpy", c.N, i)
			}
		}
	}
}

// A power of two length (the OFDM size at 30 kHz and 30.72 Msps, a USRP's
// rate) against the direct DFT.
func TestFFT3PowerOfTwo(t *testing.T) {
	for _, n := range []int{8, 1024} {
		f := NewFFT3(n)
		rng := rand.New(rand.NewPCG(uint64(n), 1))
		x := make([]complex128, n)
		for i := range x {
			x[i] = complex(rng.NormFloat64(), rng.NormFloat64())
		}
		y := append([]complex128(nil), x...)
		f.Forward(y)
		z := append([]complex128(nil), x...)
		f.Inverse(z)
		for k := range n {
			var fw, iv complex128
			for i, v := range x {
				s, c := math.Sincos(2 * math.Pi * float64(i*k%n) / float64(n))
				fw += v * complex(c, -s)
				iv += v * complex(c, s)
			}
			if cmplx.Abs(y[k]-fw) > 1e-9*float64(n) || cmplx.Abs(z[k]-iv) > 1e-9*float64(n) {
				t.Fatalf("n %d bin %d: %v %v, DFT %v %v", n, k, y[k], z[k], fw, iv)
			}
		}
	}
}

// synthOFDM builds nsym symbols of random QPSK on the used subcarriers
// (TS 38.211 5.3.1 prefixes), preceded by pre samples of noise-like
// padding; it returns the samples and the grid.
func synthOFDM(g Grid, pre, nsym int, rng *rand.Rand) ([]complex64, [][]complex128) {
	f := NewFFT3(g.N)
	x := make([]complex64, pre)
	for i := range x {
		x[i] = complex64(complex(rng.NormFloat64(), rng.NormFloat64()) * 1e-3)
	}
	grid := make([][]complex128, nsym)
	buf := make([]complex128, g.N)
	for l := range grid {
		grid[l] = make([]complex128, g.NSC)
		clear(buf)
		for k := range grid[l] {
			grid[l][k] = complex(float64(2*rng.IntN(2)-1), float64(2*rng.IntN(2)-1)) / math.Sqrt2
			buf[((k-g.NSC/2)%g.N+g.N)%g.N] = grid[l][k]
		}
		f.Inverse(buf)
		cp := g.cp(l)
		for j := g.N - cp; j < g.N; j++ {
			x = append(x, complex64(buf[j]/complex(float64(g.N), 0)))
		}
		for j := 0; j < g.N; j++ {
			x = append(x, complex64(buf[j]/complex(float64(g.N), 0)))
		}
	}
	return x, grid
}

func TestGridOffsetAndDemod(t *testing.T) {
	g := Grid15k(23.04e6, 106)
	if g.N != 1536 || g.CP != 108 || g.CP0 != 120 || g.HalfSubframe() != 11520 {
		t.Fatalf("grid %+v, half subframe %d", g, g.HalfSubframe())
	}
	rng := rand.New(rand.NewPCG(3, 4))
	const pre = 4321
	x, grid := synthOFDM(g, pre, 7*10, rng)
	if off := g.FindOffset(x); off != pre%g.HalfSubframe() {
		t.Fatalf("offset %d, want %d", off, pre%g.HalfSubframe())
	}
	f := NewFFT3(g.N)
	buf := make([]complex128, g.N)
	for l := 0; l < 14; l++ {
		d := g.Demod(f, x, pre, l, buf)
		for k := range d {
			if cmplx.Abs(d[k]-grid[l][k]) > 1e-5 {
				t.Fatalf("symbol %d subcarrier %d: %v, sent %v", l, k, d[k], grid[l][k])
			}
		}
	}
}

// A static target inside the cyclic prefix: per used subcarrier the echo is
// the transmitted value times exp(-j 2 pi f_k tau), f_k = fc + (k -
// NSC/2) 15 kHz (the fractional delay filter keeps it to 1e-3 except at the
// band edges).
func TestEchoInsideCP(t *testing.T) {
	g := Grid15k(23.04e6, 106)
	rng := rand.New(rand.NewPCG(5, 6))
	const pre = 2000
	x, grid := synthOFDM(g, pre, 14, rng)
	const fc = 1842.5e6
	r := 437.3 // 2.92 us, 67.2 samples, inside the 108 sample prefix
	tau := 2 * r / geo.SpeedOfLight
	e := g.Echo(x, 0, len(x), 0, fc, func(float64) float64 { return r }, 256)
	f := NewFFT3(g.N)
	buf := make([]complex128, g.N)
	worst := 0.0
	for l := 1; l < 13; l++ {
		d := g.Demod(f, e, pre, l, buf)
		for k := 40; k < g.NSC-40; k++ {
			want := grid[l][k] * cis(-2*math.Pi*math.Mod((fc+float64(k-g.NSC/2)*15e3)*tau, 1))
			worst = math.Max(worst, cmplx.Abs(d[k]-want))
		}
	}
	if worst > 1e-3 {
		t.Fatalf("echo off the closed form by %g", worst)
	}
	t.Logf("largest deviation from the closed form: %.2e", worst)
}

// One moving target on a random OFDM downlink: the detection gives its
// range, radial velocity and direction.
func TestSenseIQSingleTarget(t *testing.T) {
	g := Grid15k(23.04e6, 106)
	c := TDBaseline()
	c.Occasions = 256 // 18 ms, enough for the test
	rng := rand.New(rand.NewPCG(7, 8))
	const pre = 3000
	x, _ := synthOFDM(g, pre, c.Occasions+14, rng)
	trp := TRP{Orient: geo.Orientation{Bearing: 20 * deg}}
	pos := geo.Direction(40*deg, math.Pi/2-12*deg).Scale(350)
	vel := geo.Vec3{-14, 9, 1}
	tg := Target{Pos: pos, Vel: vel, RCS: 0.05, Phase: 1}
	dets := c.SenseIQ(g, x, pre, 0, trp, []Target{tg}, rng)
	if len(dets) == 0 {
		t.Fatal("no detection")
	}
	best := dets[0]
	for _, d := range dets {
		if d.SNR > best.SNR {
			best = d
		}
	}
	mid := pos.Add(vel.Scale(float64(pre+g.SymbolStart(c.Occasions/2)) / g.FS))
	taz, tzen, tr := geo.Angles(mid)
	vr := mid.Dot(vel) / mid.Norm()
	t.Logf("%d detections; R %.2f (%.2f) vr %.3f (%.3f) az %.2f (%.2f) zen %.2f (%.2f) SNR %.1f dB",
		len(dets), best.Range, tr, best.Vr, vr, best.Az/deg, taz/deg, best.Zen/deg, tzen/deg, 10*math.Log10(best.SNR))
	if math.Abs(best.Range-tr) > 2 || math.Abs(best.Vr-vr) > 0.5 ||
		math.Abs(geo.Wrap(best.Az-taz, 2*math.Pi)) > 1*deg || math.Abs(best.Zen-tzen) > 1*deg {
		t.Fatal("estimate off")
	}
}

// The 30 kHz grid at 23.04 Msps: N 768, CP 54, the first symbol of each
// half subframe 66, 14 symbols in 0.5 ms (11520 samples).
func TestGridMu1(t *testing.T) {
	g := GridMu(23.04e6, 1, 51)
	if g.N != 768 || g.CP != 54 || g.CP0 != 66 || g.HalfSubframe() != 11520 || g.SymbolStart(14) != 11520 || g.SymbolStart(1) != 66+768 {
		t.Fatalf("grid %+v, half subframe %d", g, g.HalfSubframe())
	}
}
