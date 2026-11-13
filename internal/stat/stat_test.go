// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package stat

import (
	"math"
	"testing"

	"github.com/Shiva-Marshall/tossi-senf/internal/testvec"
)

func TestAgainstScipy(t *testing.T) {
	var v struct {
		GammaP [][3]float64 `json:"gammap"`
		Chi2Q  [][3]float64 `json:"chi2q"`
		NormQ  [][2]float64 `json:"normq"`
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
	for _, c := range v.NormQ {
		if got := NormalQuantile(c[0]); math.Abs(got-c[1]) > 4e-15*math.Max(1, math.Abs(c[1])) {
			t.Fatalf("norm ppf(%g) = %.17g, scipy %.17g", c[0], got, c[1])
		}
	}
}
