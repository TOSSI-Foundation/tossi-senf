// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package radar

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
)

// monoScene builds what an nh x nv receive array hears for the transmitted
// x: the leakage at -iso dB, one moving target (snr dB per sample against
// the noise, per element) with the array steering of SenseIQ, and white
// noise at -100 dB of the transmitted sample power.
func monoScene(g Grid, c Config, x []complex64, iso, snr float64, pos, vel geo.Vec3, trp TRP, rng *rand.Rand) [][]complex64 {
	var px float64
	for _, v := range x {
		px += float64(real(v)*real(v) + imag(v)*imag(v))
	}
	px /= float64(len(x))
	noise := px * 1e-10
	amp := complex(math.Sqrt(noise*math.Pow(10, snr/10)/px), 0)
	leak := complex(float32(math.Pow(10, -iso/20)), 0)
	e := g.Echo(x, 0, len(x), 0, c.Fc, func(t float64) float64 { return pos.Add(vel.Scale(t)).Norm() }, 256)
	ph, th := lcsAngles(trp.toLCS(pos))
	sth, cth := math.Sincos(th)
	ry, rz := sth*math.Sin(ph), cth
	s := math.Sqrt(noise / 2)
	rx := make([][]complex64, c.NH*c.NV)
	for nv := 0; nv < c.NV; nv++ {
		for nh := 0; nh < c.NH; nh++ {
			st := complex64(cis(2*math.Pi*(float64(nh)*c.DH*ry+float64(nv)*c.DV*rz)) * amp)
			y := make([]complex64, len(x))
			for i := range y {
				y[i] = x[i]*leak + e[i]*st + complex(float32(s*rng.NormFloat64()), float32(s*rng.NormFloat64()))
			}
			rx[nv*c.NH+nh] = y
		}
	}
	return rx
}

// tdd silences the uplink part of DDDSU (30 kHz: 3 downlink slots, a
// special slot with 6 downlink symbols, an uplink slot) in x from the half
// subframe boundary off on.
func tdd(g Grid, x []complex64, off int) {
	slot := g.HalfSubframe()
	for i := range x {
		p := i - off
		if p < 0 {
			continue
		}
		s, in := (p/slot)%5, p%slot
		if s == 4 || (s == 3 && in >= g.SymbolStart(6)) {
			x[i] = 0
		}
	}
}

func bestDet(dets []Detection) Detection {
	best := dets[0]
	for _, d := range dets {
		if d.SNR > best.SNR {
			best = d
		}
	}
	return best
}

func TestSenseMono(t *testing.T) {
	for _, tc := range []struct {
		name   string
		nh, nv int
		tdd    bool
		fs     float64
		// weak (below 10 dB) false alarms allowed: at 30.72 Msps this
		// draw has one at 7 dB (1 in 12 draws; 0 in 12 at 23.04 Msps)
		weakFA int
	}{
		{"one port", 1, 1, false, 23.04e6, 0},
		{"2x2 array", 2, 2, false, 23.04e6, 0},
		{"2x2 array, TDD DDDSU", 2, 2, true, 23.04e6, 0},
		{"2x2 array, TDD DDDSU, 30.72 Msps (USRP)", 2, 2, true, 30.72e6, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := GridMu(tc.fs, 1, 51)
			c := MonoBaseline()
			c.Occasions = 256
			c.NH, c.NV = tc.nh, tc.nv
			rng := rand.New(rand.NewPCG(9, 10))
			const pre = 3000
			x, _ := synthOFDM(g, pre, c.Occasions+28, rng)
			if tc.tdd {
				tdd(g, x, pre)
			}
			trp := TRP{Orient: geo.Orientation{Bearing: 20 * deg}}
			pos := geo.Direction(35*deg, math.Pi/2-10*deg).Scale(320)
			vel := geo.Vec3{-12, 9, 1}
			rx := monoScene(g, c, x, 65, -10, pos, vel, trp, rng)
			off := g.FindOffset(x)
			if off != pre {
				t.Fatalf("offset %d, want %d", off, pre)
			}
			dets, err := c.SenseMono(g, x, rx, off, 0, trp)
			if err != nil {
				t.Fatal(err)
			}
			if len(dets) == 0 {
				t.Fatal("no detection")
			}
			best := bestDet(dets)
			for _, d := range dets {
				// a single element axis resolves no angle, but every value is a number
				for _, v := range []float64{d.Range, d.Vr, d.Az, d.Zen, d.SigR, d.SigVr, d.SigAz, d.SigZen} {
					if math.IsNaN(v) || math.IsInf(v, 0) {
						t.Fatalf("detection with a value that is not finite: %+v", d)
					}
				}
			}
			mid := pos.Add(vel.Scale(float64(pre+g.SymbolStart(c.Occasions/2)) / g.FS))
			taz, tzen, tr := geo.Angles(mid)
			vr := mid.Dot(vel) / mid.Norm()
			t.Logf("%d detections; R %.2f (%.2f) vr %.3f (%.3f) az %.1f (%.1f) zen %.1f (%.1f) SNR %.1f dB",
				len(dets), best.Range, tr, best.Vr, vr, best.Az/deg, taz/deg, best.Zen/deg, tzen/deg, 10*math.Log10(best.SNR))
			if math.Abs(best.Range-tr) > 4 || math.Abs(best.Vr-vr) > 1 {
				t.Fatal("range or velocity off")
			}
			if c.NH > 1 && (math.Abs(geo.Wrap(best.Az-taz, 2*math.Pi)) > 3*deg || math.Abs(best.Zen-tzen) > 3*deg) {
				t.Fatal("angle off")
			}
			if len(dets) > 1 {
				weak := 0
				for _, d := range dets {
					t.Logf("  R %.1f vr %.2f az %.1f SNR %.1f dB", d.Range, d.Vr, d.Az/deg, 10*math.Log10(d.SNR))
					if d != best && 10*math.Log10(d.SNR) < 10 && math.Abs(d.Range-tr) > 4 {
						weak++
					}
				}
				if len(dets)-1 > weak || weak > tc.weakFA {
					t.Fatalf("%d detections for one target", len(dets))
				}
			}
		})
	}
}
