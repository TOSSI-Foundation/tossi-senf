// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package radar

import (
	"fmt"
	"math"
	"sync"

	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
)

// SenseMono runs one CPI of Occasions OFDM symbols of monostatic sensing on
// what the gNB transmitted (tx) and what its own receive ports heard at the
// same radio time (rx[u], one per array element, u = nv NH + nh), from the
// sensing tap of the lower PHY (docs/monostatic-gnb-plan.md, phase 3).
// Symbol 0 of the CPI is symbol first after the half subframe boundary off.
//
// The chain is SenseIQ's (docs/senf-math.md 7.9) with the received
// resource elements measured instead of synthesized:
//  1. demodulate tx and every rx port with the same symbol timing;
//  2. per element and symbol, the LS channel estimate Y/X on the used REs
//     (selectREs);
//  3. remove the static part per element and subcarrier: the mean over the
//     CPI's symbols that use the RE. This takes out the transmit to receive
//     leakage and the static clutter before the range transform, so their
//     range sidelobes (90 dB and more above an echo) do not depend on
//     which REs each symbol used;
//  4. Hann window, range IFFT, per symbol normalization, gap filling, then
//     Detect (Doppler, CFAR, angle, blanking).
//
// The symbols of the uplink part of a TDD pattern carry nothing and are
// dropped (zero) like unused symbols.
func (c Config) SenseMono(g Grid, tx []complex64, rx [][]complex64, off, first int, t TRP) ([]Detection, error) {
	o := c.Occasions
	nu := c.NH * c.NV
	if len(rx) != nu {
		return nil, fmt.Errorf("radar: %d receive ports for a %d x %d array", len(rx), c.NH, c.NV)
	}
	if c.NSC != g.NSC {
		return nil, fmt.Errorf("radar: configuration has %d subcarriers, grid %d", c.NSC, g.NSC)
	}
	if end := off + g.SymbolStart(first+o); end > len(tx) {
		return nil, fmt.Errorf("radar: CPI needs %d samples, have %d", end, len(tx))
	}
	f3 := NewFFT3(g.N)
	buf := make([]complex128, g.N)
	X := make([][]complex128, o)
	mean := 0.0
	for l := range X {
		X[l] = g.Demod(f3, tx, off, first+l, buf)
		for _, v := range X[l] {
			mean += real(v)*real(v) + imag(v)*imag(v)
		}
	}
	mean /= float64(o * g.NSC)
	used := make([][]bool, o)
	nUsed := 0
	for l := range X {
		used[l] = make([]bool, g.NSC)
		for k, v := range X[l] {
			if real(v)*real(v)+imag(v)*imag(v) > 1e-4*mean {
				used[l][k] = true
				nUsed++
			}
		}
	}
	if nUsed == 0 {
		return nil, nil
	}
	selectREs(used, g.NSC)

	w := Hann(g.NSC)
	wsum := 0.0
	for _, v := range w {
		wsum += v
	}
	norm := make([]float64, o)
	for l := range used {
		s := 0.0
		for k, u := range used[l] {
			if u {
				s += w[k]
			}
		}
		if s > 0.1*wsum {
			norm[l] = wsum / s
		}
	}

	nr, nmax := c.RangeBins()
	cube := &Cube{U: nu, NBins: nmax, O: o, X: make([][][]complex64, nu)}
	var wg sync.WaitGroup
	for u := range nu {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f3u := NewFFT3(g.N)
			bufu := make([]complex128, g.N)
			// LS estimate per symbol and RE
			H := make([][]complex128, o)
			for l := range H {
				if norm[l] == 0 {
					continue
				}
				Y := g.Demod(f3u, rx[u], off, first+l, bufu)
				H[l] = make([]complex128, g.NSC)
				for k := range Y {
					if used[l][k] {
						a := X[l][k]
						H[l][k] = Y[k] * complex(real(a), -imag(a)) / complex(real(a)*real(a)+imag(a)*imag(a), 0)
					}
				}
			}
			// static part per subcarrier
			for k := 0; k < g.NSC; k++ {
				var s complex128
				n := 0
				for l := range H {
					if H[l] != nil && used[l][k] {
						s += H[l][k]
						n++
					}
				}
				if n == 0 {
					continue
				}
				s /= complex(float64(n), 0)
				for l := range H {
					if H[l] != nil && used[l][k] {
						H[l][k] -= s
					}
				}
			}
			cube.X[u] = make([][]complex64, nmax)
			for n := range cube.X[u] {
				cube.X[u][n] = make([]complex64, o)
			}
			f := NewFFT(nr)
			gbuf := make([]complex128, nr)
			for l := range H {
				if H[l] == nil {
					continue
				}
				clear(gbuf)
				for k := range H[l] {
					gbuf[k] = H[l][k] * complex(w[k], 0)
				}
				f.Inverse(gbuf)
				for n := 0; n < nmax; n++ {
					cube.X[u][n][l] = complex64(gbuf[n] * complex(norm[l], 0))
				}
			}
		}()
	}
	wg.Wait()
	fillGaps(cube, norm)
	if c.CleanTargets > 0 {
		return c.detectClean(t, cube, newCleanMask(c, used, norm, w)), nil
	}
	return c.Detect(t, cube), nil
}

// MonoBaseline is the monostatic configuration of the ZMQ TDD bench and of
// a USRP on n78: 30 kHz, 51 PRB (20 MHz), 3.75 GHz, every OFDM symbol of
// 512 (18.3 ms, 2.2 m/s velocity resolution), one receive port unless the
// array is set.
func MonoBaseline() Config {
	c := TDBaseline()
	c.Fc, c.Mu, c.NSC = 3.75e9, 1, 612
	c.SlowTime = 0.5e-3 / 14
	c.NH, c.NV = 1, 1
	// the DDDSU pattern (2.5 ms) of the bench and of the LiteOn DU
	c.TDDPeriod = 2.5e-3
	// successive cancellation: a strong target's range sidelobes (the gaps
	// of a varying allocation) and TDD copies leave with it (clean.go)
	c.CleanTargets = 8
	// the range sidelobes of a target from the gaps of the used RE set are
	// 7 to 9 dB down on the bench (evidence/monostatic-sidecar-20261124);
	// a small array's beam is wide
	c.SidelobeBeamDB, c.SidelobeBeamDeg = 6, 10
	c.SidelobeRange = 2 * 299792458.0 / (2 * 18.36e6)
	return c
}

// Steering returns the receive array's response to a point at pos (ENU from
// the TRP), one value per element u = nv NH + nh: exp(j 2 pi (nh DH ry +
// nv DV rz)) with the direction in the array frame, the convention of
// SenseIQ and Angles. A channel emulator multiplies element u's echo by it.
func (c Config) Steering(t TRP, pos geo.Vec3) []complex128 {
	ph, th := lcsAngles(t.toLCS(pos))
	sth, cth := math.Sincos(th)
	ry, rz := sth*math.Sin(ph), cth
	st := make([]complex128, c.NH*c.NV)
	for nv := 0; nv < c.NV; nv++ {
		for nh := 0; nh < c.NH; nh++ {
			st[nv*c.NH+nh] = cis(2 * math.Pi * (float64(nh)*c.DH*ry + float64(nv)*c.DV*rz))
		}
	}
	return st
}
