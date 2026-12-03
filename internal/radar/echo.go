// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package radar

import (
	"math"
	"math/rand/v2"

	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
)

const deg = math.Pi / 180

// Deg is one degree in radians.
const Deg = deg

// Config is one TRP's sensing configuration (docs/senf-math.md 7.4 to 7.8).
type Config struct {
	Fc            float64 // carrier, Hz
	Mu            int     // numerology, SCS = 15 kHz 2^mu
	NSC           int     // subcarriers of the carrier (12 x PRBs)
	Comb, Symbols int     // PRS comb size K and symbols per occasion L
	SymbolStart   int     // l_start
	CombOffset    int     // k_offset
	SequenceID    int     // dl-PRS-SequenceID
	OccasionSlots int     // slots between occasions (T_rs = OccasionSlots slot lengths)
	Occasions     int     // occasions per CPI (a power of two)
	// SlowTime, when set, is the slow time spacing in seconds instead of
	// OccasionSlots slots (the time domain sensing of 7.9 uses every OFDM
	// symbol: the mean symbol time)
	SlowTime float64
	// RangeOversample multiplies the range FFT length (next power of two of
	// NSC); 0 or 1: none
	RangeOversample int
	// SidelobeDB, when positive, drops a detection that has one at least
	// that many dB stronger within SidelobeRange metres, at any Doppler
	// (the dominant lobe suppression of [NIST-M] IV-E, here for the
	// residual Doppler and range sidelobes of a strong target)
	SidelobeDB    float64
	SidelobeRange float64
	// SidelobeBeamDB, when positive, drops a detection that has one at least
	// that many dB stronger in the same Doppler bin (within one) and beam
	// (within SidelobeBeamDeg), at any range: the range leakage of a strong
	// target when the subcarriers used change from slot to slot (7.9). A
	// weaker object at the same velocity and bearing is then not detected.
	SidelobeBeamDB  float64
	SidelobeBeamDeg float64
	// TDDPeriod, when positive, is the period of the TDD pattern in
	// seconds: a detection at a Doppler offset of a multiple of 1/TDDPeriod
	// from a stronger one at the same range is dropped (tddGhost)
	TDDPeriod float64
	// CleanTargets, when positive, makes SenseMono detect by successive
	// cancellation (clean.go), up to this many targets per CPI.
	CleanTargets int
	// CleanKappa is the residual guard of the cancellation (clean.go):
	// a candidate weaker than this times the power the extracted targets'
	// responses put in its cell is their residual. 0: CleanKappaDefault.
	CleanKappa float64

	TxPowerDBm    float64
	ElementGainDB float64 // maximum element gain, dBi (TR 38.901 table 7.3-1: 8)
	NoiseFigureDB float64
	SelfIntDB     float64 // TR 38.765 6.2 X; math.Inf(-1) for none
	NH, NV        int     // URA columns and rows
	DH, DV        float64 // element spacing, wavelengths

	RMax         float64 // m, last range bin kept
	PFA          float64 // per cell false alarm probability of the CFAR
	GuardR       int     // CFAR guard cells each side, range
	GuardD       int     // and Doppler
	TrainR       int     // CFAR training cells beyond the guard, range
	TrainD       int     // and Doppler
	SigmaFactorR float64 // eta of 7.8 for range, velocity and angles
	SigmaFactorV float64
	SigmaFactorA float64
	FloorR       float64 // floor of the reported range sigma, m
	FloorV       float64 // of the radial velocity sigma, m/s
	FloorA       float64 // of the angle sigmas, rad
	// NoLocalMax turns off the 3 x 3 local maximum condition of the CFAR
	// (step 7), for measuring the per cell false alarm rate only.
	NoLocalMax bool
}

// Baseline is TR 38.765 baseline configuration 1 with the sensing RS and
// processing of docs/senf-math.md 7.4 and 7.6: 4 GHz, 30 kHz, 273 PRB,
// 52 dBm, 8 x 8 elements at half a wavelength, comb 2 with 2 symbols, an
// occasion every slot (0.5 ms), 128 occasions.
func Baseline() Config {
	return Config{
		Fc: 4e9, Mu: 1, NSC: 3276, Comb: 2, Symbols: 2, OccasionSlots: 1, Occasions: 128,
		TxPowerDBm: 52, ElementGainDB: 8, NoiseFigureDB: 5, SelfIntDB: math.Inf(-1),
		NH: 8, NV: 8, DH: 0.5, DV: 0.5,
		RMax: 1000, PFA: 1e-6, GuardR: 4, GuardD: 2, TrainR: 8, TrainD: 4,
		// docs/senf-math.md 7.8, from tools/radareval (log 2026-11-13)
		SigmaFactorR: 2, SigmaFactorV: 2, SigmaFactorA: 1.2,
		FloorR: 0.01, FloorV: 0.01, FloorA: 0.02 * deg,
	}
}

// SCS returns the subcarrier spacing, Hz.
func (c Config) SCS() float64 { return 15e3 * math.Ldexp(1, c.Mu) }

// Lambda returns the wavelength.
func (c Config) Lambda() float64 { return geo.SpeedOfLight / c.Fc }

// SlotLen returns the slot length, s.
func (c Config) SlotLen() float64 { return math.Ldexp(1e-3, -c.Mu) }

// Trs returns the occasion spacing, s.
func (c Config) Trs() float64 {
	if c.SlowTime > 0 {
		return c.SlowTime
	}
	return float64(c.OccasionSlots) * c.SlotLen()
}

// CPI returns the coherent processing interval, s.
func (c Config) CPI() float64 { return float64(c.Occasions) * c.Trs() }

// Period returns the unambiguous radial velocity interval lambda/(2 T_rs)
// (docs/senf-math.md 3.3).
func (c Config) Period() float64 { return c.Lambda() / (2 * c.Trs()) }

// NoisePower returns the noise variance per resource element, W:
// k T0 Delta f F, times 1 + 10^(X/10) with self interference.
func (c Config) NoisePower() float64 {
	n := math.Pow(10, (-174+10*math.Log10(c.SCS())+c.NoiseFigureDB-30)/10)
	if !math.IsInf(c.SelfIntDB, -1) {
		n *= 1 + math.Pow(10, c.SelfIntDB/10)
	}
	return n
}

// REPower returns the transmit power per resource element, W (beta = 1).
func (c Config) REPower() float64 {
	return math.Pow(10, (c.TxPowerDBm-30)/10) / float64(c.NSC)
}

// ElementGain returns the TR 38.901 table 7.3-1 element power gain
// (linear) at LCS zenith th and azimuth ph.
func (c Config) ElementGain(ph, th float64) float64 {
	v := (th/deg - 90) / 65
	h := geo.Wrap(ph, 2*math.Pi) / deg / 65
	a := -math.Min(-(-math.Min(12*v*v, 30) - math.Min(12*h*h, 30)), 30)
	return math.Pow(10, (c.ElementGainDB+a)/10)
}

// Target is a point target in the TRP's local ENU frame (origin at the TRP)
// at the start of the CPI, moving at constant velocity.
type Target struct {
	Pos, Vel geo.Vec3
	RCS      float64 // m^2, for this CPI
	Phase    float64 // initial phase, rad
}

// TRP is the antenna of one TRP: its LCS orientation (bearing counter
// clockwise from North, downtilt, slant, docs/senf-math.md 1.6).
type TRP struct {
	Orient geo.Orientation
}

// toLCS returns the LCS components of an ENU vector: GCS (North, West, Up)
// rotated by the inverse of the orientation matrix.
func (t TRP) toLCS(e geo.Vec3) geo.Vec3 {
	g := geo.Vec3{e[1], -e[0], e[2]}
	r := t.Orient.Matrix()
	var l geo.Vec3
	for i := 0; i < 3; i++ {
		l[i] = r[0][i]*g[0] + r[1][i]*g[1] + r[2][i]*g[2]
	}
	return l
}

// lcsAngles returns the LCS azimuth and zenith of an LCS vector.
func lcsAngles(l geo.Vec3) (ph, th float64) {
	return math.Atan2(l[1], l[0]), math.Atan2(math.Hypot(l[0], l[1]), l[2])
}

// symbol is one PRS symbol of an occasion: its time from the start of the
// CPI, the first active subcarrier and the PRS values on the active
// subcarriers.
type symbol struct {
	t     float64
	first int
	a     []complex128
}

// occasion returns the PRS symbols of occasion o (docs/senf-math.md 7.4).
func (c Config) occasion(o int) []symbol {
	slot := o * c.OccasionSlots
	ns := slot % (10 << c.Mu)
	out := make([]symbol, c.Symbols)
	for i := range out {
		l := c.SymbolStart + i
		full := PRSSymbol(c.SequenceID, ns, l, i, c.Comb, c.CombOffset, c.NSC, 1)
		first := (c.CombOffset + combOffset(c.Comb, i)) % c.Comb
		var a []complex128
		for k := first; k < c.NSC; k += c.Comb {
			a = append(a, full[k])
		}
		out[i] = symbol{t: float64(slot)*c.SlotLen() + SymbolStart(c.Mu, ns, l), first: first, a: a}
	}
	return out
}

// occasionEchoes returns, for occasion o, the PRS symbols and for every
// target h and symbol i the echo on the active subcarriers before the
// receive element phase, echo[h][i][j] = a(k) A_h g_h exp(j phi_h)
// exp(-j 2 pi f_k tau_h(t_i)), and the receive steering vector
// steer[h][i][u] (docs/senf-math.md 7.5).
func (c Config) occasionEchoes(t TRP, targets []Target, o int) (syms []symbol, echo [][][]complex128, steer [][][]complex128) {
	syms = c.occasion(o)
	nu := c.NH * c.NV
	lam := c.Lambda()
	df := c.SCS()
	pre := c.REPower()
	echo = make([][][]complex128, len(targets))
	steer = make([][][]complex128, len(targets))
	for hi, h := range targets {
		echo[hi] = make([][]complex128, len(syms))
		steer[hi] = make([][]complex128, len(syms))
		for i, s := range syms {
			e := make([]complex128, len(s.a))
			st := make([]complex128, nu)
			echo[hi][i], steer[hi][i] = e, st
			p := h.Pos.Add(h.Vel.Scale(s.t))
			r := p.Norm()
			if r == 0 {
				continue
			}
			ph, th := lcsAngles(t.toLCS(p))
			g := c.ElementGain(ph, th) // transmit and receive: g^2 in power, g in amplitude
			const fourPi = 4 * math.Pi
			amp := math.Sqrt(pre*lam*lam*h.RCS/(fourPi*fourPi*fourPi*r*r*r*r)) * g
			tau := 2 * r / geo.SpeedOfLight
			sth, cth := math.Sincos(th)
			ry, rz := sth*math.Sin(ph), cth
			for nv := 0; nv < c.NV; nv++ {
				for nh := 0; nh < c.NH; nh++ {
					st[nv*c.NH+nh] = cis(2 * math.Pi * (float64(nh)*c.DH*ry + float64(nv)*c.DV*rz))
				}
			}
			// exp(-j 2 pi f_k tau) on the active subcarriers, f_k = fc + (k - NSC/2) df,
			// recomputed every 64 steps to bound the recurrence error
			base := complex(amp, 0) * cis(h.Phase)
			step := cis(-2 * math.Pi * float64(c.Comb) * df * tau)
			var cur complex128
			for j := range s.a {
				if j%64 == 0 {
					k := s.first + j*c.Comb
					f := c.Fc + float64(k-c.NSC/2)*df
					cur = base * cis(-2*math.Pi*math.Mod(f*tau, 1))
				} else {
					cur *= step
				}
				e[j] = cur * s.a[j]
			}
		}
	}
	return syms, echo, steer
}

// receive writes into y[i][j] what element u receives: noise plus the sum
// of the echoes. The transmitted symbol multiplies the echo only; the noise
// is added after the channel, as in TS 38.901 7.9.4 (y = H x + n).
func (c Config) receive(u int, echo, steer [][][]complex128, y [][]complex128, rng *rand.Rand) {
	sigma := math.Sqrt(c.NoisePower() / 2)
	for i := range y {
		row := y[i]
		for j := range row {
			row[j] = complex(sigma*rng.NormFloat64(), sigma*rng.NormFloat64())
		}
		for h := range echo {
			st := steer[h][i][u]
			for j, e := range echo[h][i] {
				row[j] += e * st
			}
		}
	}
}

// Synthesize returns the received values of occasion o at every receive
// element and active resource element: y[u][i][j] for element u (row major,
// u = n_v NH + n_h), symbol i of the occasion and its j-th active
// subcarrier (docs/senf-math.md 7.5), with the transmitted symbols.
func (c Config) Synthesize(t TRP, targets []Target, o int, rng *rand.Rand) (y [][][]complex128, syms []symbol) {
	syms, echo, steer := c.occasionEchoes(t, targets, o)
	y = make([][][]complex128, c.NH*c.NV)
	for u := range y {
		y[u] = make([][]complex128, len(syms))
		for i, s := range syms {
			y[u][i] = make([]complex128, len(s.a))
		}
		c.receive(u, echo, steer, y[u], rng)
	}
	return y, syms
}

func cis(x float64) complex128 {
	s, c := math.Sincos(x)
	return complex(c, s)
}

// DrawRCS returns sigma_M sigma_S for one CPI (TR 38.901 7.9.2.1):
// 10 lg sigma_S normal with spread s dB and mean -(ln 10/20) s^2 so that
// E[sigma_S] = 1; sigma_D = 1.
func DrawRCS(rng *rand.Rand, meanDBsm, spreadDB float64) float64 {
	mu := -math.Ln10 / 20 * spreadDB * spreadDB
	return math.Pow(10, (meanDBsm+mu+rng.NormFloat64()*spreadDB)/10)
}
