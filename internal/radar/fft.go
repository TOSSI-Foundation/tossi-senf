// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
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
	return newPow2(n)
}

func newPow2(n int) *FFT {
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

// FFT3 is an FFT of the OFDM sizes: length 3 * 2^k (for example 1536 at
// 15 kHz and 23.04 Msps) with one radix-3 step on three power of two
// transforms, X[k] = sum_{r<3} W_N^(r k) F_r[k mod M], M = N/3, F_r the
// transform of x[3m + r]; or length 2^k (for example 1024 at 30 kHz and
// 30.72 Msps, a USRP's rate) with the power of two transform. Unscaled like
// FFT.
type FFT3 struct {
	pow2     bool
	n, m     int
	sub      *FFT
	fwd, inv []complex128 // W_N^j, j < n
	bufs     [3][]complex128
}

// NewFFT3 returns the plan for length n = 3 * 2^k or 2^k.
func NewFFT3(n int) *FFT3 {
	if n > 0 && n&(n-1) == 0 {
		return &FFT3{pow2: true, n: n, sub: newPow2(n)}
	}
	if n%3 != 0 || (n/3)&(n/3-1) != 0 {
		panic("radar: FFT3 length must be 3 times a power of two, or a power of two")
	}
	f := &FFT3{n: n, m: n / 3, sub: newPow2(n / 3), fwd: make([]complex128, n), inv: make([]complex128, n)}
	for j := range f.fwd {
		s, c := math.Sincos(-2 * math.Pi * float64(j) / float64(n))
		f.fwd[j], f.inv[j] = complex(c, s), complex(c, -s)
	}
	for r := range f.bufs {
		f.bufs[r] = make([]complex128, f.m)
	}
	return f
}

// Len returns the transform length.
func (f *FFT3) Len() int { return f.n }

// Forward transforms x in place with exp(-j...).
func (f *FFT3) Forward(x []complex128) { f.run(x, false) }

// Inverse transforms x in place with exp(+j...), without the 1/N factor.
func (f *FFT3) Inverse(x []complex128) { f.run(x, true) }

func (f *FFT3) run(x []complex128, inverse bool) {
	if len(x) != f.n {
		panic("radar: FFT3 input length")
	}
	if f.pow2 {
		f.sub.run(x, inverse)
		return
	}
	tw := f.fwd
	for r := 0; r < 3; r++ {
		b := f.bufs[r]
		for m := range b {
			b[m] = x[3*m+r]
		}
		f.sub.run(b, inverse)
	}
	if inverse {
		tw = f.inv
	}
	for k := 0; k < f.n; k++ {
		km := k % f.m
		x[k] = f.bufs[0][km] + tw[k%f.n]*f.bufs[1][km] + tw[(2*k)%f.n]*f.bufs[2][km]
	}
}
