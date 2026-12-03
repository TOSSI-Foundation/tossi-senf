// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package radar is the gNB side of the waveform emulation (docs/senf-math.md
// 7.4 to 7.8): a PRS structured sensing reference signal, the echo of
// moving targets at every resource element and receive element, and the
// mono-static processing that turns them into Level C points (range-Doppler
// FFT, CFAR, angle). It is a test tool, not part of the SenF.
package radar

import "math"

// Gold returns n bits of the length-31 Gold sequence of TS 38.211 clause
// 5.2.1 for c_init.
func Gold(cinit uint32, n int) []byte {
	const nc = 1600
	total := n + nc + 31
	x1 := make([]byte, total)
	x2 := make([]byte, total)
	x1[0] = 1
	for i := 0; i < 31; i++ {
		x2[i] = byte(cinit>>i) & 1
	}
	for i := 0; i+31 < total; i++ {
		x1[i+31] = x1[i+3] ^ x1[i]
		x2[i+31] = x2[i+3] ^ x2[i+2] ^ x2[i+1] ^ x2[i]
	}
	c := make([]byte, n)
	for i := range c {
		c[i] = x1[i+nc] ^ x2[i+nc]
	}
	return c
}

// PRSInit is c_init of TS 38.211 clause 7.4.1.7.2 for sequence ID nID
// (0..4095), slot ns of the frame and symbol l of the slot (14 symbols per
// slot, normal cyclic prefix).
func PRSInit(nID, ns, l int) uint32 {
	lo := uint64(nID % 1024)
	v := (uint64(1)<<22)*uint64(nID/1024) + (uint64(1)<<10)*uint64(14*ns+l+1)*(2*lo+1) + lo
	return uint32(v % (1 << 31))
}

// PRSSequence returns r(0..m-1) of TS 38.211 clause 7.4.1.7.2.
func PRSSequence(cinit uint32, m int) []complex128 {
	c := Gold(cinit, 2*m)
	r := make([]complex128, m)
	s := 1 / math.Sqrt2
	for i := range r {
		r[i] = complex(s*float64(1-2*int(c[2*i])), s*float64(1-2*int(c[2*i+1])))
	}
	return r
}

// combOffset is k' of TS 38.211 table 7.4.1.7.3-1 for comb size k and
// symbol i = l - l_start of the resource.
func combOffset(k, i int) int {
	tab := map[int][]int{
		2:  {0, 1, 0, 1, 0, 1, 0, 1, 0, 1, 0, 1},
		4:  {0, 2, 1, 3, 0, 2, 1, 3, 0, 2, 1, 3},
		6:  {0, 3, 1, 4, 2, 5, 0, 3, 1, 4, 2, 5},
		12: {0, 6, 3, 9, 1, 7, 4, 10, 2, 8, 5, 11},
	}
	return tab[k][i]
}

// PRSSymbol returns the subcarrier values of one PRS symbol on a carrier of
// nsc subcarriers (TS 38.211 clause 7.4.1.7.3, k = 0 the lowest subcarrier
// of the carrier): a(k) = beta r(m) for k = m K + ((koff + k'(i)) mod K),
// zero elsewhere. i is the symbol index inside the resource, l the symbol
// in the slot.
func PRSSymbol(nID, ns, l, i, comb, koff, nsc int, beta float64) []complex128 {
	first := (koff + combOffset(comb, i)) % comb
	m := (nsc - first + comb - 1) / comb
	r := PRSSequence(PRSInit(nID, ns, l), m)
	a := make([]complex128, nsc)
	for j, v := range r {
		a[first+j*comb] = complex(beta, 0) * v
	}
	return a
}

// SymbolStart returns the start time, in seconds from the start of the
// slot, of symbol l (0..13) of a slot with numerology mu and normal cyclic
// prefix (TS 38.211 clause 5.3.1): N_u = 2048 kappa 2^-mu, N_CP = 144
// kappa 2^-mu, plus 16 kappa for the symbols at the start of each half
// subframe (l = 0 or 7 2^mu in the subframe), kappa T_c = 1/30.72 MHz.
func SymbolStart(mu, ns, l int) float64 {
	const kt = 1.0 / 30.72e6
	scale := math.Ldexp(1, -mu)
	t := 0.0
	for i := 0; i < l; i++ {
		t += symbolLen(mu, ns, i, scale) * kt
	}
	return t
}

func symbolLen(mu, ns, l int, scale float64) float64 {
	// in units of kappa T_c: N_u + N_CP = (2048 + 144) 2^-mu
	n := 2192 * scale
	// symbol index within the subframe
	inSub := (ns%(1<<mu))*14 + l
	if inSub%(7<<mu) == 0 {
		n += 16
	}
	return n
}
