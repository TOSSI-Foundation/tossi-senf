// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package stat has the distribution functions the SenF needs: chi-square
// quantiles for gating (docs/senf-math.md 5.4) and confidence scaling (2.6),
// and the normal quantile.
package stat

import "math"

// GammaP is the regularized lower incomplete gamma function P(a, x) for
// a > 0, x >= 0: the series for x < a+1, else the continued fraction for
// Q = 1 - P (modified Lentz), as in Numerical Recipes 6.2.
func GammaP(a, x float64) float64 {
	if a <= 0 || x < 0 || math.IsNaN(x) {
		return math.NaN()
	}
	if x == 0 {
		return 0
	}
	lg, _ := math.Lgamma(a)
	if x < a+1 {
		sum, del := 1/a, 1/a
		for n := 1; n < 1000; n++ {
			del *= x / (a + float64(n))
			sum += del
			if math.Abs(del) < math.Abs(sum)*1e-16 {
				break
			}
		}
		return sum * math.Exp(-x+a*math.Log(x)-lg)
	}
	const tiny = 1e-300
	b := x + 1 - a
	c := 1 / tiny
	d := 1 / b
	h := d
	for i := 1; i < 1000; i++ {
		an := -float64(i) * (float64(i) - a)
		b += 2
		d = an*d + b
		if math.Abs(d) < tiny {
			d = tiny
		}
		c = b + an/c
		if math.Abs(c) < tiny {
			c = tiny
		}
		d = 1 / d
		del := d * c
		h *= del
		if math.Abs(del-1) < 1e-16 {
			break
		}
	}
	return 1 - math.Exp(-x+a*math.Log(x)-lg)*h
}

// Chi2CDF is the chi-square distribution function with k degrees of freedom.
func Chi2CDF(x float64, k int) float64 {
	if x <= 0 {
		return 0
	}
	return GammaP(float64(k)/2, x/2)
}

// Chi2Quantile returns x with Chi2CDF(x, k) = p, 0 < p < 1, by bisection
// to full float64 precision. k = 2 has the closed form -2 ln(1 - p).
func Chi2Quantile(p float64, k int) float64 {
	if !(p > 0 && p < 1) || k < 1 {
		return math.NaN()
	}
	if k == 2 {
		return -2 * math.Log1p(-p)
	}
	lo, hi := 0.0, float64(k)+10
	for Chi2CDF(hi, k) < p {
		hi *= 2
	}
	for i := 0; i < 200; i++ {
		mid := 0.5 * (lo + hi)
		if mid == lo || mid == hi {
			break
		}
		if Chi2CDF(mid, k) < p {
			lo = mid
		} else {
			hi = mid
		}
	}
	return 0.5 * (lo + hi)
}

// NormalQuantile returns the standard normal quantile of p: a start from
// erfinv, then Newton steps on Phi(x) = erfc(-x/sqrt2)/2, which is accurate
// in the tails where Go's Erfinv/Erfcinv lose about 1e-12 relative.
func NormalQuantile(p float64) float64 {
	if !(p > 0 && p < 1) {
		return math.NaN()
	}
	x := math.Sqrt2 * math.Erfinv(2*p-1)
	for i := 0; i < 2; i++ {
		var f float64
		if x < 0 {
			f = 0.5*math.Erfc(-x/math.Sqrt2) - p
		} else {
			f = (1 - p) - 0.5*math.Erfc(x/math.Sqrt2) // Phi(x) - p on the upper tail
		}
		pdf := math.Exp(-0.5*x*x) / math.Sqrt(2*math.Pi)
		x -= f / pdf
	}
	return x
}
