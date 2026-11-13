// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package radar

import (
	"math"
	"math/bits"
)

// FFT is a radix-2 decimation in time FFT of one power of two length with
// precomputed twiddles and bit reversal. Transform is unscaled:
// X[k] = sum_n x[n] exp(-+j 2 pi k n / N).
type FFT struct {
	n        int
	fwd, inv []complex128 // per stage twiddles, stage of size s at offset s/2 - 1
	rev      []int
}

// NewFFT returns the plan for length n (a power of two, at least 1).
func NewFFT(n int) *FFT {
	if n < 1 || n&(n-1) != 0 {
		panic("radar: FFT length must be a power of two")
	}
	f := &FFT{n: n, fwd: make([]complex128, max(n-1, 0)), inv: make([]complex128, max(n-1, 0)), rev: make([]int, n)}
	for size := 2; size <= n; size <<= 1 {
		off := size/2 - 1
		for k := 0; k < size/2; k++ {
			s, c := math.Sincos(-2 * math.Pi * float64(k) / float64(size))
			f.fwd[off+k] = complex(c, s)
			f.inv[off+k] = complex(c, -s)
		}
	}
	shift := 64 - bits.Len(uint(n-1))
	for i := range f.rev {
		if n > 1 {
			f.rev[i] = int(bits.Reverse64(uint64(i)) >> shift)
		}
	}
	return f
}

// Len returns the transform length.
func (f *FFT) Len() int { return f.n }

// Forward transforms x in place with exp(-j...).
func (f *FFT) Forward(x []complex128) { f.run(x, false) }

// Inverse transforms x in place with exp(+j...), without the 1/N factor.
func (f *FFT) Inverse(x []complex128) { f.run(x, true) }

func (f *FFT) run(x []complex128, inverse bool) {
	n := f.n
	if len(x) != n {
		panic("radar: FFT input length")
	}
	for i, r := range f.rev {
		if i < r {
			x[i], x[r] = x[r], x[i]
		}
	}
	tab := f.fwd
	if inverse {
		tab = f.inv
	}
	for size := 2; size <= n; size <<= 1 {
		half := size / 2
		tw := tab[half-1 : size-1]
		for start := 0; start < n; start += size {
			lo := x[start : start+half]
			hi := x[start+half : start+size]
			for k, w := range tw {
				a, b := lo[k], hi[k]*w
				lo[k], hi[k] = a+b, a-b
			}
		}
	}
}

// NextPow2 returns the smallest power of two at least n.
func NextPow2(n int) int {
	p := 1
	for p < n {
		p <<= 1
	}
	return p
}

// Hann returns the n point symmetric Hann window
// w[k] = 0.5 - 0.5 cos(2 pi k / (n - 1)) (docs/senf-math.md 7.6).
func Hann(n int) []float64 {
	w := make([]float64, n)
	if n == 1 {
		w[0] = 1
		return w
	}
	for k := range w {
		w[k] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(k)/float64(n-1))
	}
	return w
}
