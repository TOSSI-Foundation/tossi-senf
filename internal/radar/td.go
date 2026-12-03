// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package radar

import (
	"math"
	"math/cmplx"
	"math/rand/v2"
	"sync"

	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
)

// Time domain sensing on a real downlink (docs/senf-math.md 7.9): the
// transmitted waveform is the gNB's own downlink, sample by sample; the
// echo of each target is that waveform delayed (fractionally), with the
// carrier phase of the delay at every sample, so inter-symbol interference
// beyond the cyclic prefix and the Doppler inside a symbol are physical.
// The processing then works on the resource elements the gNB used.

// Grid is the OFDM grid of a carrier at sample rate FS (TS 38.211 5.3.1):
// FFT size N = FS / SCS, cyclic prefix 144 N / 2048, and 16 kappa more
// (16 N 2^mu / 2048) for the first symbol of each half subframe, which has
// 7 * 2^mu symbols; NSC used subcarriers centred on the carrier.
type Grid struct {
	FS      float64
	N       int
	CP, CP0 int
	NSC     int
	// Sym is the number of symbols per half subframe, 7 * 2^mu (0 means 7:
	// 15 kHz)
	Sym int
}

// Grid15k returns the 15 kHz grid at fs with prb resource blocks.
func Grid15k(fs float64, prb int) Grid { return GridMu(fs, 0, prb) }

// GridMu returns the grid of numerology mu (SCS 15 kHz 2^mu) at fs with prb
// resource blocks.
func GridMu(fs float64, mu, prb int) Grid {
	n := int(math.Round(fs / (15e3 * math.Ldexp(1, mu))))
	cp := 144 * n / 2048
	return Grid{FS: fs, N: n, CP: cp, CP0: cp + 16*n<<mu/2048, NSC: 12 * prb, Sym: 7 << mu}
}

// sym returns the symbols per half subframe.
func (g Grid) sym() int {
	if g.Sym == 0 {
		return 7
	}
	return g.Sym
}

// HalfSubframe returns the samples of a half subframe (0.5 ms).
func (g Grid) HalfSubframe() int { return g.CP0 + g.N + (g.sym()-1)*(g.CP+g.N) }

// cp returns the cyclic prefix of symbol i (counted from a half subframe
// boundary).
func (g Grid) cp(i int) int {
	if i%g.sym() == 0 {
		return g.CP0
	}
	return g.CP
}

// SymbolStart returns where symbol i starts, in samples after a half
// subframe boundary.
func (g Grid) SymbolStart(i int) int {
	q, r := i/g.sym(), i%g.sym()
	s := q * g.HalfSubframe()
	if r > 0 {
		s += g.CP0 + g.N + (r-1)*(g.CP+g.N)
	}
	return s
}

// FindOffset returns the position of a half subframe boundary in x, in
// [0, HalfSubframe()), as the maximum of the cyclic prefix correlation
// sum |<cp, end of symbol>| over up to 8 half subframes (van de Beek,
// Sandell, Borjesson, IEEE TSP 45(7), 1997, with the NR prefix lengths).
func (g Grid) FindOffset(x []complex64) int {
	hs := g.HalfSubframe()
	k := min(8, len(x)/hs-1)
	best, bestOff := -1.0, 0
	for off := 0; off < hs; off++ {
		m := 0.0
		for q := 0; q < k; q++ {
			for i := 0; i < g.sym(); i++ {
				s := off + q*hs + g.SymbolStart(i)
				c := g.cp(i)
				var acc complex128
				for j := 0; j < c; j++ {
					acc += complex128(x[s+j]) * cmplx.Conj(complex128(x[s+j+g.N]))
				}
				m += cmplx.Abs(acc)
			}
		}
		if m > best {
			best, bestOff = m, off
		}
	}
	return bestOff
}

// Demod returns the NSC used subcarriers of symbol i after the half
// subframe boundary off: the FFT window starts after the cyclic prefix;
// subcarrier k is bin k - NSC/2 (mod N), the carrier centre at DC.
func (g Grid) Demod(f *FFT3, x []complex64, off, i int, buf []complex128) []complex128 {
	s := off + g.SymbolStart(i) + g.cp(i)
	for j := 0; j < g.N; j++ {
		buf[j] = complex128(x[s+j])
	}
	f.Forward(buf)
	out := make([]complex128, g.NSC)
	for k := range out {
		out[k] = buf[((k-g.NSC/2)%g.N+g.N)%g.N]
	}
	return out
}

// fracTaps is the length of the windowed sinc fractional delay filter.
const fracTaps = 32

// delayed returns x delayed by d samples at sample n (band limited
// interpolation, Blackman windowed sinc of fracTaps taps); samples outside
// x are zero.
func delayed(x []complex64, n int, d float64, taps []float64) complex128 {
	p := float64(n) - d
	i0 := int(math.Floor(p))
	var acc complex128
	for t := 0; t < fracTaps; t++ {
		i := i0 - fracTaps/2 + 1 + t
		if i < 0 || i >= len(x) {
			continue
		}
		acc += complex128(x[i]) * complex(taps[t], 0)
	}
	return acc
}

// fracFilter returns the taps for the fractional part mu = p - floor(p).
func fracFilter(mu float64) []float64 {
	taps := make([]float64, fracTaps)
	for t := range taps {
		u := float64(t-fracTaps/2+1) - mu // distance of tap t from p
		sinc := 1.0
		if u != 0 {
			sinc = math.Sin(math.Pi*u) / (math.Pi * u)
		}
		// Blackman window over (-L/2, L/2)
		w := 0.42 + 0.5*math.Cos(2*math.Pi*u/fracTaps) + 0.08*math.Cos(4*math.Pi*u/fracTaps)
		taps[t] = sinc * w
	}
	return taps
}

// Echo returns the echo of one point target for the samples [from, to) of
// x, before amplitude: x delayed by tau(t) = 2 R(t) / c with the carrier
// phase exp(-j 2 pi fc tau(t)) at every sample, t = t0 + n / FS. The
// delay is held per block of block samples (the target moves a few
// millimetres in an OFDM symbol); the phase is exact per sample.
func (g Grid) Echo(x []complex64, from, to int, t0, fc float64, rng func(t float64) float64, block int) []complex64 {
	out := make([]complex64, to-from)
	for b := from; b < to; b += block {
		end := min(b+block, to)
		tm := t0 + float64(b+end)/2/g.FS
		d := 2 * rng(tm) / geo.SpeedOfLight * g.FS
		// the interpolation point is p = n - d: its fractional part is
		// that of -d
		taps := fracFilter(math.Ceil(d) - d)
		for n := b; n < end; n++ {
			t := t0 + float64(n)/g.FS
			tau := 2 * rng(t) / geo.SpeedOfLight
			ph := cis(-2 * math.Pi * math.Mod(fc*tau, 1))
			out[n-from] = complex64(delayed(x, n, d, taps) * ph)
		}
	}
	return out
}

// SenseIQ runs one CPI of Occasions OFDM symbols on the downlink x: symbol
// 0 of the CPI is symbol first after the half subframe boundary off, and
// targets are given at the time of x[0] (t = 0). It returns the detections
// (docs/senf-math.md 7.9; the chain after the range profiles is 7.6).
// c.Mu must be 0 and c.NSC = g.NSC; c.SlowTime is the mean symbol time.
func (c Config) SenseIQ(g Grid, x []complex64, off, first int, t TRP, targets []Target, rng *rand.Rand) []Detection {
	o := c.Occasions
	f3 := NewFFT3(g.N)
	buf := make([]complex128, g.N)
	// the transmitted symbols and the used resource elements
	tx := make([][]complex128, o)
	mean := 0.0
	for l := range tx {
		tx[l] = g.Demod(f3, x, off, first+l, buf)
		for _, v := range tx[l] {
			mean += real(v)*real(v) + imag(v)*imag(v)
		}
	}
	mean /= float64(o * g.NSC)
	used := make([][]bool, o)
	nUsed := 0
	pUsed := 0.0
	for l := range tx {
		used[l] = make([]bool, g.NSC)
		for k, v := range tx[l] {
			p := real(v)*real(v) + imag(v)*imag(v)
			// OCUDU's unused REs are digital zeros, 60 dB and more below the
			// used ones, whose power differs by channel (up to 10 dB)
			if p > 1e-4*mean {
				used[l][k] = true
				nUsed++
				pUsed += p
			}
		}
	}
	if nUsed == 0 {
		return nil
	}
	selectREs(used, g.NSC)
	// digital units to W per resource element: a used RE carries the
	// carrier power over NSC subcarriers (as 7.4, beta = 1)
	scale := math.Sqrt(c.REPower() / (pUsed / float64(nUsed)))

	// samples of the CPI and the echoes, demodulated
	from := off + g.SymbolStart(first)
	to := off + g.SymbolStart(first+o)
	lam := c.Lambda()
	nu := c.NH * c.NV
	echo := make([][][]complex128, len(targets))  // [h][l][k]
	steer := make([][][]complex128, len(targets)) // [h][l][u]
	for hi, h := range targets {
		r := func(tt float64) float64 { return h.Pos.Add(h.Vel.Scale(tt)).Norm() }
		e := g.Echo(x, from, to, 0, c.Fc, r, 256)
		// Demod expects sample indices of x: wrap the echo in a full length
		// view
		full := make([]complex64, to)
		copy(full[from:], e)
		echo[hi] = make([][]complex128, o)
		steer[hi] = make([][]complex128, o)
		for l := 0; l < o; l++ {
			tl := float64(off+g.SymbolStart(first+l)) / g.FS
			p := h.Pos.Add(h.Vel.Scale(tl))
			rr := p.Norm()
			ph, th := lcsAngles(t.toLCS(p))
			const fourPi = 4 * math.Pi
			amp := scale * math.Sqrt(lam*lam*h.RCS/(fourPi*fourPi*fourPi*rr*rr*rr*rr)) * c.ElementGain(ph, th)
			d := g.Demod(f3, full, off, first+l, buf)
			a := complex(amp, 0) * cis(h.Phase)
			for k := range d {
				d[k] *= a
			}
			echo[hi][l] = d
			sth, cth := math.Sincos(th)
			ry, rz := sth*math.Sin(ph), cth
			st := make([]complex128, nu)
			for nv := 0; nv < c.NV; nv++ {
				for nh := 0; nh < c.NH; nh++ {
					st[nv*c.NH+nh] = cis(2 * math.Pi * (float64(nh)*c.DH*ry + float64(nv)*c.DV*rz))
				}
			}
			steer[hi][l] = st
		}
	}
	for l := range tx {
		for k := range tx[l] {
			tx[l][k] *= complex(scale, 0)
		}
	}

	// per element: received REs (echoes plus thermal noise per RE, drawn in
	// the frequency domain, which for white noise is the same distribution
	// as noise added to the samples), LS estimate on the used REs, window,
	// range IFFT (7.6 steps 1 to 3)
	nr, nmax := c.RangeBins()
	cube := &Cube{U: nu, NBins: nmax, O: o, X: make([][][]complex64, nu)}
	for u := range cube.X {
		cube.X[u] = make([][]complex64, nmax)
		for n := range cube.X[u] {
			cube.X[u][n] = make([]complex64, o)
		}
	}
	w := Hann(g.NSC)
	sigma := math.Sqrt(c.NoisePower() / 2)
	// per symbol gain: the window weight of the used REs. Normalizing each
	// symbol's profile by it keeps the slow time amplitude of a target
	// constant whatever the gNB scheduled in that symbol; without it the
	// slot and frame structure of the resource use modulates the slow time
	// and puts copies of every target at multiples of 1 kHz and 100 Hz of
	// Doppler. Symbols using under a tenth of the weight are left out
	// (zero), as unused (docs/senf-math.md 7.9).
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
	var wg sync.WaitGroup
	for ch := 0; ch < chunks; ch++ {
		rr := rand.New(rand.NewPCG(rng.Uint64(), rng.Uint64()))
		wg.Add(1)
		go func() {
			defer wg.Done()
			f := NewFFT(nr)
			gbuf := make([]complex128, nr)
			for u := ch; u < nu; u += chunks {
				for l := 0; l < o; l++ {
					clear(gbuf)
					for k := 0; k < g.NSC; k++ {
						if !used[l][k] {
							continue
						}
						y := complex(sigma*rr.NormFloat64(), sigma*rr.NormFloat64())
						for h := range echo {
							y += steer[h][l][u] * echo[h][l][k]
						}
						a := tx[l][k]
						gbuf[k] = y * cmplx.Conj(a) / complex(real(a)*real(a)+imag(a)*imag(a), 0) * complex(w[k], 0)
					}
					f.Inverse(gbuf)
					row := cube.X[u]
					for n := 0; n < nmax; n++ {
						row[n][l] = complex64(gbuf[n] * complex(norm[l], 0))
					}
				}
			}
		}()
	}
	wg.Wait()
	fillGaps(cube, norm)
	return c.Detect(t, cube)
}

// fillGaps fills the slow time samples of dropped symbols (norm 0) by
// linear interpolation between the nearest kept symbols, for gaps of up to
// 4 symbols (docs/senf-math.md 7.9). A scheduler that leaves a symbol of
// every slot (nearly) empty, as OCUDU does with symbol 8, would otherwise
// gate the slow time every 1 ms and give each target Doppler copies every
// 1 kHz about 20 dB down. The interpolated samples are estimates, not
// observations; at 50 m/s and 1.8 GHz the Doppler phase moves 0.27 rad per
// symbol, so the error of a one symbol gap is under 4 %.
func fillGaps(cube *Cube, norm []float64) {
	o := len(norm)
	for l := 0; l < o; l++ {
		if norm[l] != 0 {
			continue
		}
		p, q := l-1, l+1
		for p >= 0 && norm[p] == 0 {
			p--
		}
		for q < o && norm[q] == 0 {
			q++
		}
		if p < 0 || q >= o || q-p > 5 {
			continue
		}
		a := float32(l-p) / float32(q-p)
		for u := range cube.X {
			for n := range cube.X[u] {
				row := cube.X[u][n]
				row[l] = row[p]*complex(1-a, 0) + row[q]*complex(a, 0)
			}
		}
	}
}

// selectREs makes every symbol of the CPI use the same subcarriers
// (docs/senf-math.md 7.9): K, the subcarriers used by at least 98 % of the
// full symbols, or on comb symbols (DMRS, even subcarriers only) K's even
// part. A symbol that does not cover its set is dropped (no subcarrier).
// Symbols covering only part of the set (around the SSB and system
// information, about one slot in ten) keep the part they cover. The range
// response of a target is then the same in most symbols: when symbols use
// different sets, a target between two range bins
// has a different complex peak in each (its residual phase is linear in
// the subcarrier index), and the slot periodic pattern of the scheduler
// puts copies of it every 1 kHz of Doppler.
var loadedTenths, keepPercent = 3, 95

func selectREs(used [][]bool, nsc int) {
	comb := make([]bool, len(used))
	n := make([]int, len(used))
	most := 0
	for l, u := range used {
		var even, odd int
		for k, v := range u {
			if v {
				if k%2 == 0 {
					even++
				} else {
					odd++
				}
			}
		}
		comb[l] = even > 0 && float64(odd) < 0.05*float64(even)
		n[l] = even + odd
		if !comb[l] && n[l] > most {
			most = n[l]
		}
	}
	// the set is taken over the loaded symbols, relative to the fullest of
	// the CPI: with a partly loaded cell (a UE scheduled on a part of the
	// band that changes from slot to slot) no symbol fills the band, and
	// the set is then what the loaded symbols have in common
	full := 0
	count := make([]int, nsc)
	for l, u := range used {
		if !comb[l] && n[l] > 0 && 10*n[l] > loadedTenths*most {
			full++
			for k, v := range u {
				if v {
					count[k]++
				}
			}
		}
	}
	set := make([]bool, nsc)
	for k := range set {
		set[k] = full > 0 && 50*count[k] >= 49*full
	}
	for l, u := range used {
		need, have := 0, 0
		for k := range u {
			if set[k] && (!comb[l] || k%2 == 0) {
				need++
				if u[k] {
					have++
				}
			}
		}
		// a symbol covering keepPercent of its set or more keeps the set;
		// less is dropped (and filled, fillGaps), so that every kept symbol
		// uses the same subcarriers
		ok := need > 0 && 100*have >= keepPercent*need
		for k := range u {
			u[k] = ok && u[k] && set[k] && (!comb[l] || k%2 == 0)
		}
	}
}

// TDBaseline is the configuration of the time domain sensing on the OCUDU
// ZMQ test cell: band n3, 1842.5 MHz, 20 MHz (106 PRB) at 15 kHz, 46 dBm,
// an emulated 8 x 8 array at half a wavelength, CPI of 512 OFDM symbols
// (36.6 ms).
func TDBaseline() Config {
	c := Baseline()
	c.Fc, c.Mu, c.NSC, c.TxPowerDBm = 1842.5e6, 0, 1272, 46
	// 512 OFDM symbols (36.6 ms, 2.2 m/s velocity resolution): one CPI
	// then takes about a second on the 24 core test host, next to the gNB
	c.Occasions = 512
	c.SlowTime = 0.5e-3 / 7
	c.GuardR, c.TrainR = 2, 6
	// two range resolutions of 19.08 MHz
	c.SidelobeDB, c.SidelobeRange = 15, 2*geo.SpeedOfLight/(2*19.08e6)
	// a partly loaded cell: the range leakage of 7.9 at the target's Doppler
	c.SidelobeBeamDB, c.SidelobeBeamDeg = 10, 3
	return c
}
