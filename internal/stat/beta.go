// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package stat

import "math"

// BetaI is the regularized incomplete beta function I_x(a, b) for a, b > 0
// and 0 <= x <= 1: the continued fraction of Numerical Recipes 6.4 (modified
// Lentz), on x or, by I_x(a, b) = 1 - I_{1-x}(b, a), on 1 - x, whichever
// converges fast (x < (a+1)/(a+b+2)).
func BetaI(a, b, x float64) float64 {
	if a <= 0 || b <= 0 || x < 0 || x > 1 || math.IsNaN(x) {
		return math.NaN()
	}
	if x == 0 || x == 1 {
		return x
	}
	la, _ := math.Lgamma(a)
	lb, _ := math.Lgamma(b)
	lab, _ := math.Lgamma(a + b)
	front := math.Exp(lab - la - lb + a*math.Log(x) + b*math.Log1p(-x))
	if x < (a+1)/(a+b+2) {
		return front * betaCF(a, b, x) / a
	}
	return 1 - front*betaCF(b, a, 1-x)/b
}

func betaCF(a, b, x float64) float64 {
	const tiny = 1e-300
	qab, qap, qam := a+b, a+1, a-1
	c := 1.0
	d := 1 - qab*x/qap
	if math.Abs(d) < tiny {
		d = tiny
	}
	d = 1 / d
	h := d
	for m := 1; m < 10000; m++ {
		fm := float64(m)
		m2 := 2 * fm
		aa := fm * (b - fm) * x / ((qam + m2) * (a + m2))
		d = 1 + aa*d
		if math.Abs(d) < tiny {
			d = tiny
		}
		c = 1 + aa/c
		if math.Abs(c) < tiny {
			c = tiny
		}
		d = 1 / d
		h *= d * c
		aa = -(a + fm) * (qab + fm) * x / ((a + m2) * (qap + m2))
		d = 1 + aa*d
		if math.Abs(d) < tiny {
			d = tiny
		}
		c = 1 + aa/c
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
	return h
}

// CAThreshold returns the factor alpha of a cell averaging CFAR on a map
// whose cells are, under noise only, sums of u exponentials (a non-coherent
// sum over u channels): the cell under test Z is declared when
// Z > alpha/m * S, S the sum of the m training cells, with
// P_FA = 1 - I_{alpha/(m+alpha)}(u, m u) (docs/senf-math.md 7.7).
// For u = 1 this is alpha = m (pfa^(-1/m) - 1).
func CAThreshold(pfa float64, m, u int) float64 {
	if pfa <= 0 || pfa >= 1 || m < 1 || u < 1 {
		return math.NaN()
	}
	fa := func(alpha float64) float64 {
		return 1 - BetaI(float64(u), float64(m*u), alpha/(float64(m)+alpha))
	}
	lo, hi := 0.0, 1.0
	for fa(hi) > pfa {
		hi *= 2
	}
	for i := 0; i < 200 && hi-lo > 1e-14*hi; i++ {
		mid := (lo + hi) / 2
		if fa(mid) > pfa {
			lo = mid
		} else {
			hi = mid
		}
	}
	return (lo + hi) / 2
}
