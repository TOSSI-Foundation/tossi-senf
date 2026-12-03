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

// chainVectors is tools/oracle/radar_chain.py's output: an independent
// numpy implementation of docs/senf-math.md 7.4 to 7.7.
type chainVectors struct {
	Cfg struct {
		Fc                                  float64
		Mu, Nsc, Comb, L, Lstart, Koff, Nid int
		OccSlots                            int `json:"occ_slots"`
		O                                   int
		PtxDBm                              float64 `json:"ptx_dbm"`
		Gmax, Nf                            float64
		NH, NV                              int
		DH, DV, Rmax, Pfa                   float64
		Gr, Gd, Tr, Td                      int
		BearingDeg                          float64 `json:"bearing_deg"`
	}
	Targets   [][4]any
	Shape     [4]int
	Y0, Y     [2][]float64
	CubeShape [3]int `json:"cube_shape"`
	Cube      [2][]float64
	P         []float64
	Alpha     float64
	M         int
	Cells     [][3]float64
	Dets      []struct {
		N, D                                int
		Range, Vr, Phi, Theta, Az, Zen, SNR float64
	}
}

func (v chainVectors) config() (Config, TRP) {
	c := v.Cfg
	return Config{
		Fc: c.Fc, Mu: c.Mu, NSC: c.Nsc, Comb: c.Comb, Symbols: c.L, SymbolStart: c.Lstart, CombOffset: c.Koff,
		SequenceID: c.Nid, OccasionSlots: c.OccSlots, Occasions: c.O, TxPowerDBm: c.PtxDBm, ElementGainDB: c.Gmax,
		NoiseFigureDB: c.Nf, SelfIntDB: math.Inf(-1), NH: c.NH, NV: c.NV, DH: c.DH, DV: c.DV, RMax: c.Rmax,
		PFA: c.Pfa, GuardR: c.Gr, GuardD: c.Gd, TrainR: c.Tr, TrainD: c.Td,
		SigmaFactorR: 1, SigmaFactorV: 1, SigmaFactorA: 1,
	}, TRP{Orient: geo.Orientation{Bearing: c.BearingDeg * deg}}
}

func (v chainVectors) targets() []Target {
	var ts []Target
	for _, t := range v.Targets {
		p, vel := t[0].([]any), t[1].([]any)
		var tg Target
		for i := 0; i < 3; i++ {
			tg.Pos[i], tg.Vel[i] = p[i].(float64), vel[i].(float64)
		}
		tg.RCS, tg.Phase = t[2].(float64), t[3].(float64)
		ts = append(ts, tg)
	}
	return ts
}

func (v chainVectors) received(which [2][]float64) [][][][]complex128 {
	s := v.Shape
	y := make([][][][]complex128, s[0])
	idx := 0
	for o := range y {
		y[o] = make([][][]complex128, s[1])
		for u := range y[o] {
			y[o][u] = make([][]complex128, s[2])
			for i := range y[o][u] {
				y[o][u][i] = make([]complex128, s[3])
				for j := range y[o][u][i] {
					y[o][u][i][j] = complex(which[0][idx], which[1][idx])
					idx++
				}
			}
		}
	}
	return y
}

func TestChainAgainstNumpy(t *testing.T) {
	var v chainVectors
	testvec.Load(t, "radar_chain", &v)
	c, trp := v.config()

	// 7.5: the noise free echo, closed form at every element and RE
	c0 := c
	c0.NoiseFigureDB = math.Inf(-1)
	want0 := v.received(v.Y0)
	peak := 0.0
	for _, a := range want0[0][0][0] {
		peak = math.Max(peak, cmplx.Abs(a))
	}
	rng := rand.New(rand.NewPCG(1, 1))
	for o := range want0 {
		y, _ := c0.Synthesize(trp, v.targets(), o, rng)
		for u := range y {
			for i := range y[u] {
				for j, got := range y[u][i] {
					if d := cmplx.Abs(got - want0[o][u][i][j]); d > 1e-9*peak {
						t.Fatalf("echo o %d u %d i %d j %d: %v, numpy %v", o, u, i, j, got, want0[o][u][i][j])
					}
				}
			}
		}
	}

	// 7.6 steps 1 to 3 on the oracle's noisy values
	cube := c.MeasureFrom(v.received(v.Y))
	cs := v.CubeShape
	if cube.U != cs[0] || cube.NBins != cs[1] || cube.O != cs[2] {
		t.Fatalf("cube %d %d %d, numpy %v", cube.U, cube.NBins, cube.O, cs)
	}
	big := 0.0
	for i := range v.Cube[0] {
		big = math.Max(big, math.Hypot(v.Cube[0][i], v.Cube[1][i]))
	}
	idx := 0
	for u := 0; u < cs[0]; u++ {
		for n := 0; n < cs[1]; n++ {
			for o := 0; o < cs[2]; o++ {
				// single precision storage: 1e-6 of the largest value
				if d := cmplx.Abs(complex128(cube.X[u][n][o]) - complex(v.Cube[0][idx], v.Cube[1][idx])); d > 1e-6*big {
					t.Fatalf("range profile u %d n %d o %d: %v, numpy %v", u, n, o, cube.X[u][n][o], complex(v.Cube[0][idx], v.Cube[1][idx]))
				}
				idx++
			}
		}
	}

	// steps 4 to 6
	p := c.Doppler(cube)
	pmax := 0.0
	for _, x := range v.P {
		pmax = math.Max(pmax, x)
	}
	for n := range p {
		for d := range p[n] {
			if math.Abs(p[n][d]-v.P[n*cube.O+d]) > 1e-5*pmax {
				t.Fatalf("P[%d][%d] = %g, numpy %g", n, d, p[n][d], v.P[n*cube.O+d])
			}
		}
	}

	// step 7 and 7.7
	cells := c.CFAR(p, cube.U)
	if len(cells) != len(v.Cells) {
		t.Fatalf("%d CFAR cells, numpy %d", len(cells), len(v.Cells))
	}
	for i, k := range cells {
		w := v.Cells[i]
		if k.n != int(w[0]) || k.d != int(w[1]) || math.Abs(k.noise-w[2]) > 1e-5*w[2] {
			t.Fatalf("cell %d: %+v, numpy %v", i, k, w)
		}
	}

	// steps 8 and 9 (Detect reruns 4 to 7 on a fresh cube)
	dets := c.Detect(trp, c.MeasureFrom(v.received(v.Y)))
	if len(dets) != len(v.Dets) {
		t.Fatalf("%d detections, numpy %d", len(dets), len(v.Dets))
	}
	for i, d := range dets {
		w := v.Dets[i]
		if math.Abs(d.Range-w.Range) > 1e-4 || math.Abs(d.Vr-w.Vr) > 1e-5 || math.Abs(d.PhiLCS-w.Phi) > 1e-6 ||
			math.Abs(d.ThetaLCS-w.Theta) > 1e-6 || math.Abs(geo.Wrap(d.Az-w.Az, 2*math.Pi)) > 1e-6 ||
			math.Abs(d.Zen-w.Zen) > 1e-6 || math.Abs(d.SNR-w.SNR) > 1e-4*w.SNR {
			t.Fatalf("detection %d:\n go    %+v\n numpy %+v", i, d, w)
		}
		t.Logf("detection %d: R %.2f m, vr %.3f m/s, az %.2f, zen %.2f, SNR %.1f dB", i, d.Range, d.Vr, d.Az/deg, d.Zen/deg, 10*math.Log10(d.SNR))
	}
}
