// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package stat

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/TOSSI-Foundation/tossi-senf/internal/testvec"
)

func TestAgainstScipy(t *testing.T) {
	var v struct {
		GammaP [][3]float64 `json:"gammap"`
		Chi2Q  [][3]float64 `json:"chi2q"`
		NormQ  [][2]float64 `json:"normq"`
		BetaI  [][4]float64 `json:"betai"`
		CAThr  [][4]float64 `json:"cathr"`
	}
	testvec.Load(t, "stat", &v)
	for _, c := range v.GammaP {
		if got := GammaP(c[0], c[1]); math.Abs(got-c[2]) > 1e-13 {
			t.Fatalf("P(%g, %g) = %.17g, scipy %.17g", c[0], c[1], got, c[2])
		}
	}
	for _, c := range v.Chi2Q {
		if got := Chi2Quantile(c[1], int(c[0])); math.Abs(got-c[2]) > 1e-10*math.Max(1, c[2]) {
			t.Fatalf("chi2 ppf(%g, %g) = %.17g, scipy %.17g", c[1], c[0], got, c[2])
		}
	}
	for _, c := range v.BetaI {
		// the prefactor exp(lnG(a+b) - lnG(a) - lnG(b) + ...) loses about
		// 1e-16 times lnG(a+b) (3e4 for b = 5000): 1e-10 relative is that bound
		if got := BetaI(c[0], c[1], c[2]); math.Abs(got-c[3]) > 1e-10*math.Max(c[3], 1e-300) && math.Abs(got-c[3]) > 1e-300 {
			t.Fatalf("I_%g(%g, %g) = %.17g, scipy %.17g", c[2], c[0], c[1], got, c[3])
		}
	}
	for _, c := range v.CAThr {
		if got := CAThreshold(c[0], int(c[1]), int(c[2])); math.Abs(got-c[3]) > 1e-9*c[3] {
			t.Fatalf("CA alpha(pfa %g, m %g, u %g) = %.17g, scipy %.17g", c[0], c[1], c[2], got, c[3])
		}
	}
	for _, c := range v.NormQ {
		if got := NormalQuantile(c[0]); math.Abs(got-c[1]) > 4e-15*math.Max(1, math.Abs(c[1])) {
			t.Fatalf("norm ppf(%g) = %.17g, scipy %.17g", c[0], got, c[1])
		}
	}
}

// Monte Carlo of the CA-CFAR false alarm rate of docs/senf-math.md 7.7:
// cells are sums of u unit exponentials.
func TestCAThresholdMonteCarlo(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 7))
	gam := func(u int) float64 {
		s := 0.0
		for i := 0; i < u; i++ {
			s += rng.ExpFloat64()
		}
		return s
	}
	for _, c := range []struct{ m, u int }{{16, 1}, {24, 16}, {48, 64}} {
		const pfa, n = 3e-3, 200000
		alpha := CAThreshold(pfa, c.m, c.u)
		hits := 0
		for i := 0; i < n; i++ {
			s := 0.0
			for j := 0; j < c.m; j++ {
				s += gam(c.u)
			}
			if gam(c.u) > alpha/float64(c.m)*s {
				hits++
			}
		}
		// 3 sigma of a binomial with n p = 600
		got := float64(hits) / n
		if math.Abs(got-pfa) > 3*math.Sqrt(pfa/n) {
			t.Fatalf("m %d u %d: P_FA %g, want %g", c.m, c.u, got, pfa)
		}
		t.Logf("m %d u %d: alpha %.4f, P_FA %.5f (want %g)", c.m, c.u, alpha, got, pfa)
	}
	if a := CAThreshold(1e-4, 16, 1); math.Abs(a-16*(math.Pow(1e-4, -1.0/16)-1)) > 1e-10 {
		t.Fatalf("u = 1 closed form: %g", a)
	}
}
