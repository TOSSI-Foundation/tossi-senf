// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package radar

import (
	"math"
	"math/cmplx"
	"testing"

	"github.com/TOSSI-Foundation/tossi-senf/internal/testvec"
)

type vectors struct {
	PRS []struct {
		NID, NS, L int
		CInit      uint32
		Bits       string
		Re, Im     []float64
	} `json:"prs"`
	FFT []struct {
		N                      int
		XR, XI, FR, FI, IR, II []float64
	} `json:"fft"`
}

func load(t *testing.T) vectors {
	var v vectors
	testvec.Load(t, "radar", &v)
	return v
}

func TestFFTAgainstNumpy(t *testing.T) {
	for _, c := range load(t).FFT {
		f := NewFFT(c.N)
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
				t.Fatalf("n %d bin %d: %v %v, numpy %v %v", c.N, i, y[i], z[i], complex(c.FR[i], c.FI[i]), complex(c.IR[i], c.II[i]))
			}
		}
	}
}

func TestPRSAgainstPy3gpp(t *testing.T) {
	for _, c := range load(t).PRS {
		ci := PRSInit(c.NID, c.NS, c.L)
		if ci != c.CInit {
			t.Fatalf("c_init(%d, %d, %d) = %d, oracle %d", c.NID, c.NS, c.L, ci, c.CInit)
		}
		bits := Gold(ci, len(c.Bits))
		for i := range bits {
			if bits[i] != c.Bits[i]-'0' {
				t.Fatalf("c(%d) for c_init %d differs from nrPRBS", i, ci)
			}
		}
		r := PRSSequence(ci, len(c.Re))
		for i := range r {
			if cmplx.Abs(r[i]-complex(c.Re[i], c.Im[i])) > 1e-15 {
				t.Fatalf("r(%d) = %v, nrSymbolModulate %v", i, r[i], complex(c.Re[i], c.Im[i]))
			}
		}
	}
}

// c_init worked by hand from TS 38.211 7.4.1.7.2.
func TestPRSInitByHand(t *testing.T) {
	for _, c := range []struct {
		nid, ns, l int
		want       uint32
	}{
		{0, 0, 0, 1024},           // 2^10 * 1 * 1
		{1, 0, 0, 3073},           // 2^10 * 1 * 3 + 1
		{4095, 19, 13, 599499775}, // 3 * 2^22 + 2^10 * 280 * 2047 + 1023
	} {
		if got := PRSInit(c.nid, c.ns, c.l); got != c.want {
			t.Fatalf("c_init(%d, %d, %d) = %d, want %d", c.nid, c.ns, c.l, got, c.want)
		}
	}
}

// With L = K symbols the comb pattern of table 7.4.1.7.3-1 covers every
// subcarrier exactly once per resource.
func TestCombCoversCarrier(t *testing.T) {
	for _, comb := range []int{2, 4, 6, 12} {
		for koff := 0; koff < comb; koff++ {
			const nsc = 120
			seen := make([]int, nsc)
			for i := 0; i < comb; i++ {
				a := PRSSymbol(7, 1, i, i, comb, koff, nsc, 1)
				for k, v := range a {
					if v != 0 {
						seen[k]++
						if math.Abs(cmplx.Abs(v)-1) > 1e-15 {
							t.Fatalf("|a| = %g", cmplx.Abs(v))
						}
					}
				}
			}
			for k, n := range seen {
				if n != 1 {
					t.Fatalf("comb %d offset %d: subcarrier %d used %d times", comb, koff, k, n)
				}
			}
		}
	}
}

// A subframe lasts 1 ms whatever mu (the 16 kappa extensions at the start
// of each half subframe make up the difference); at mu = 1 every slot is a
// half subframe and lasts 0.5 ms.
func TestSymbolTiming(t *testing.T) {
	for mu := 0; mu <= 3; mu++ {
		total := 0.0
		for ns := 0; ns < 1<<mu; ns++ {
			total += SymbolStart(mu, ns, 14)
		}
		if math.Abs(total-1e-3) > 1e-15 {
			t.Fatalf("mu %d: subframe %g s", mu, total)
		}
	}
	for ns := 0; ns < 2; ns++ {
		if d := SymbolStart(1, ns, 14) - 0.5e-3; math.Abs(d) > 1e-15 {
			t.Fatalf("mu 1 slot %d: off by %g s", ns, d)
		}
	}
	// mu = 1: symbol 0 is (2192 / 2 + 16) / 30.72 MHz, symbol 1 2192 / 2
	if d := SymbolStart(1, 0, 1) - 1112/30.72e6; math.Abs(d) > 1e-15 {
		t.Fatalf("mu 1 symbol 0: %g", d)
	}
	if d := SymbolStart(1, 0, 2) - (1112+1096)/30.72e6; math.Abs(d) > 1e-15 {
		t.Fatalf("mu 1 symbol 1: %g", d)
	}
}
