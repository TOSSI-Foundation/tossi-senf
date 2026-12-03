// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package radar

import (
	"math"
	"math/cmplx"

	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
)

// Successive cancellation (CLEAN) for the monostatic chain.
//
// Every step from the channel estimate H(k, l) to the range-Doppler map is
// linear, and the gNB's own resource grid tells exactly which REs each
// symbol used. So the response of a point target at fractional range bin r
// and Doppler bin d is known exactly: the pipeline applied to
//
//	H(k, l) = exp(-j 2 pi k r / Nr) exp(+j 2 pi l d / O) on the used REs,
//
// with the same static removal, window, per symbol normalization, gap
// filling and Doppler processing (unit). Its range sidelobes (the gaps of
// the used RE set) and Doppler copies (the TDD gating and dropped symbols)
// are part of that response. Detecting the strongest cell, fitting the
// response there with one complex amplitude per element (least squares
// over the whole map) and subtracting it removes the target with its
// sidelobes and copies; the next strongest cell is then a target of its
// own. On the Sionna RT bench (evidence/sionna-isac-20261126), with the
// gNB's varying allocation, this took the drone detection rate from 29 %
// to 84 % and the false detections from 8.8 to 2.0 per CPI.
//
// A target near zero Doppler is mostly removed with the static scene, and
// then its TDD copies are its strongest cells. The cell is therefore
// explained by the most likely of: a target there, or a target whose TDD
// copy lies there (k = +-1, +-2 periods), by the energy each hypothesis'
// response explains over the whole map.
//
// The cancellation is not perfect (fractional position, two targets in one
// range bin): on the bench it leaves at most -7 dB of the subtracted
// response in a cell. A candidate cell weaker than Config.CleanKappa times the
// power the extracted targets' responses put there is taken as their
// residual, not as a target.

// CleanKappaDefault is the residual guard of the cancellation (see
// above) when Config.CleanKappa is not set.
const CleanKappaDefault = 0.25

// cleanMask is what the unit response needs from SenseMono: the REs each
// symbol used, the window and the per symbol normalization, grouped for
// speed into symbol patterns (symbols with the same used REs) and
// subcarrier classes (subcarriers used by the same patterns).
type cleanMask struct {
	o, nsc, nr, nmax int
	w                []float64
	norm             []float64
	pat              []int     // per symbol: its pattern, -1 when the symbol is dropped
	pats             [][]bool  // per pattern: the REs
	class            []int     // per subcarrier: its class, -1 when no pattern uses it
	classPats        [][]bool  // per class: the patterns that use its subcarriers
	classSyms        []float64 // per class: symbols (kept, of its patterns) that use its subcarriers
	pairs            [][2]int  // (pattern, class) with common subcarriers
}

func newCleanMask(c Config, used [][]bool, norm []float64, w []float64) *cleanMask {
	m := &cleanMask{o: len(used), nsc: c.NSC, w: w, norm: norm}
	m.nr, m.nmax = c.RangeBins()
	m.pat = make([]int, m.o)
	key := map[string]int{}
	for l, u := range used {
		m.pat[l] = -1
		if norm[l] == 0 {
			continue
		}
		b := make([]byte, len(u))
		for k, v := range u {
			if v {
				b[k] = 1
			}
		}
		p, ok := key[string(b)]
		if !ok {
			p = len(m.pats)
			key[string(b)] = p
			m.pats = append(m.pats, u)
		}
		m.pat[l] = p
	}
	ckey := map[string]int{}
	m.class = make([]int, m.nsc)
	for k := 0; k < m.nsc; k++ {
		m.class[k] = -1
		b := make([]byte, len(m.pats))
		any := false
		for p, u := range m.pats {
			if u[k] {
				b[p] = 1
				any = true
			}
		}
		if !any {
			continue
		}
		cl, ok := ckey[string(b)]
		if !ok {
			cl = len(m.classPats)
			ckey[string(b)] = cl
			ps := make([]bool, len(m.pats))
			for p := range ps {
				ps[p] = b[p] == 1
			}
			m.classPats = append(m.classPats, ps)
		}
		m.class[k] = cl
	}
	m.classSyms = make([]float64, len(m.classPats))
	for l, p := range m.pat {
		if p < 0 {
			continue
		}
		for cl, ps := range m.classPats {
			if ps[p] {
				m.classSyms[cl]++
			}
		}
		_ = l
	}
	for p := range m.pats {
		for cl, ps := range m.classPats {
			if ps[p] {
				m.pairs = append(m.pairs, [2]int{p, cl})
			}
		}
	}
	return m
}

// unit is the complex range-Doppler map (Doppler fftshifted, as Doppler
// leaves it) of a unit target at fractional range bin r and Doppler bin d
// (0 = zero Doppler): the pipeline of SenseMono and Detect applied to it.
// After the static removal, the target's H(k, l) on a used RE is
// R(k) (e(l) - c(class(k))) with R(k) = exp(-j 2 pi k r / Nr), e(l) =
// exp(j 2 pi l d / O) and c the mean of e over the symbols that use the
// class; its range profile in symbol l is then
// norm(l) sum over classes C of (e(l) - c(C)) G(pattern(l), C)(n), with
// G(p, C) the windowed range transform of R over the subcarriers of
// pattern p in class C, computed once per r.
func (m *cleanMask) unit(c Config, r float64, g map[[2]int][]complex128, d float64) [][]complex64 {
	o := m.o
	e := make([]complex128, o)
	for l := range e {
		e[l] = cmplx.Exp(complex(0, 2*math.Pi*float64(l)*d/float64(o)))
	}
	cc := make([]complex128, len(m.classPats))
	for cl, ps := range m.classPats {
		var s complex128
		for l, p := range m.pat {
			if p >= 0 && ps[p] {
				s += e[l]
			}
		}
		if m.classSyms[cl] > 0 {
			cc[cl] = s / complex(m.classSyms[cl], 0)
		}
	}
	cube := &Cube{U: 1, NBins: m.nmax, O: o, X: [][][]complex64{make([][]complex64, m.nmax)}}
	for n := range cube.X[0] {
		cube.X[0][n] = make([]complex64, o)
	}
	for l, p := range m.pat {
		if p < 0 {
			continue
		}
		for _, pc := range m.pairs {
			if pc[0] != p {
				continue
			}
			f := complex(m.norm[l], 0) * (e[l] - cc[pc[1]])
			gv := g[pc]
			for n := 0; n < m.nmax; n++ {
				cube.X[0][n][l] += complex64(f * gv[n])
			}
		}
	}
	fillGaps(cube, m.norm)
	c.Doppler(cube)
	return cube.X[0]
}

// rangeTransforms are the G(p, C) of unit for range bin r.
func (m *cleanMask) rangeTransforms(r float64) map[[2]int][]complex128 {
	f := NewFFT(m.nr)
	out := map[[2]int][]complex128{}
	for _, pc := range m.pairs {
		buf := make([]complex128, m.nr)
		u := m.pats[pc[0]]
		for k := 0; k < m.nsc; k++ {
			if u[k] && m.class[k] == pc[1] {
				buf[k] = cmplx.Exp(complex(0, -2*math.Pi*float64(k)*r/float64(m.nr))) * complex(m.w[k], 0)
			}
		}
		f.Inverse(buf)
		out[pc] = buf[:m.nmax]
	}
	return out
}

// fitAll is the least squares amplitude per element of the unit map P in
// the measured maps X over the whole map, and the energy it explains.
func fitAll(X [][][]complex64, P [][]complex64) ([]complex128, float64) {
	a := make([]complex128, len(X))
	var den float64
	for i := range P {
		for _, p := range P[i] {
			den += float64(real(p)*real(p) + imag(p)*imag(p))
		}
	}
	if den == 0 {
		return a, 0
	}
	var e float64
	for u := range X {
		var num complex128
		for i := range P {
			for j, p := range P[i] {
				num += cmplx.Conj(complex128(p)) * complex128(X[u][i][j])
			}
		}
		a[u] = num / complex(den, 0)
		e += real(num*cmplx.Conj(num)) / den
	}
	return a, e
}

// detectClean is Detect by successive cancellation (see the top of the
// file) on the measured cube, with the mask of the REs SenseMono used.
func (c Config) detectClean(t TRP, cube *Cube, m *cleanMask) []Detection {
	p := c.Doppler(cube)
	o := cube.O
	step := 0.0
	if c.TDDPeriod > 0 {
		step = float64(o) * c.SlowTime / c.TDDPeriod
	}
	kappa := c.CleanKappa
	if kappa <= 0 {
		kappa = CleanKappaDefault
	}
	model := make([][]float64, len(p))
	for i := range model {
		model[i] = make([]float64, len(p[i]))
	}
	var out []Detection
	for len(out) < c.CleanTargets {
		var best cell
		found := false
		for _, k := range c.CFAR(p, cube.U) {
			if p[k.n][k.d] <= kappa*model[k.n][k.d] {
				continue
			}
			if !found || p[k.n][k.d] > p[best.n][best.d] {
				best, found = k, true
			}
		}
		if !found {
			break
		}
		n, d := best.n, best.d
		v := p[n][d]
		rho := v/best.noise - 1
		if rho <= 0 {
			break
		}
		r := float64(n) + interp(p[n-1][d], v, p[n+1][d])
		dd := float64(d-o/2) + interp(p[n][(d+o-1)%o], v, p[n][(d+1)%o])
		hyps := []float64{dd}
		for _, k := range []float64{-2, -1, 1, 2} {
			if h := dd + k*step; step > 0 && math.Abs(h) < float64(o/2) {
				hyps = append(hyps, h)
			}
		}
		g := m.rangeTransforms(r)
		var bestP [][]complex64
		var bestA []complex128
		bestE, bestH := -1.0, dd
		for _, h := range hyps {
			P := m.unit(c, r, g, h)
			a, e := fitAll(cube.X, P)
			if e > bestE {
				bestE, bestH, bestP, bestA = e, h, P, a
			}
		}
		// the fractional position by Gauss-Newton on the exact response: an
		// interpolated peak 0.05 bins off leaves -25 dB of a strong target
		// (TestCleanExactPositionExperiment), the true one -57 dB
		r, bestH, bestP, bestA = m.refine(c, cube.X, r, bestH, 2)
		out = append(out, c.detection(t, r, bestH, rho, v, bestA))
		for u := range cube.X {
			for i := range cube.X[u] {
				for j := range cube.X[u][i] {
					x := bestA[u] * complex128(bestP[i][j])
					cube.X[u][i][j] -= complex64(x)
					model[i][j] += real(x)*real(x) + imag(x)*imag(x)
				}
			}
		}
		for i := range p {
			for j := range p[i] {
				var s float64
				for u := range cube.X {
					x := cube.X[u][i][j]
					s += float64(real(x)*real(x) + imag(x)*imag(x))
				}
				p[i][j] = s
			}
		}
	}
	return out
}

// detection is a detection's estimates and uncertainties (7.8) at
// fractional range bin r, Doppler bin d (0 = zero Doppler), SNR rho, map
// power v and element snapshot snap.
func (c Config) detection(t TRP, r, d, rho, v float64, snap []complex128) Detection {
	nr, _ := c.RangeBins()
	lam := c.Lambda()
	df := c.SCS()
	nsc := float64(c.NSC)
	oo := float64(c.Occasions)
	binR := geo.SpeedOfLight / (2 * float64(nr) * df)
	det := Detection{RangeBin: r, DopplerBin: d, SNR: rho, power: v}
	det.Range = det.RangeBin * binR
	det.Vr = geo.Wrap(-lam*det.DopplerBin/(2*oo*c.Trs()), c.Period())
	det.PhiLCS, det.ThetaLCS = c.Angles(snap)
	det.Az, det.Zen, _ = geo.Angles(t.Orient.LCSToENU(det.PhiLCS, det.ThetaLCS))
	u := float64(len(snap))
	det.SigR = math.Max(c.SigmaFactorR*geo.SpeedOfLight/(4*math.Pi*df)*math.Sqrt(6/(u*rho*(nsc*nsc-1))), c.FloorR)
	det.SigVr = math.Max(c.SigmaFactorV*lam/(4*math.Pi*c.Trs())*math.Sqrt(6/(u*rho*(oo*oo-1))), c.FloorV)
	nh, nv := float64(c.NH), float64(c.NV)
	// one element along an axis resolves no angle on it: the spatial
	// frequency is unknown over its whole period (not 6/0, which turns
	// into NaN below where a is 0)
	sPsiH, sPsiV := 1.0, 1.0
	if nh > 1 {
		sPsiH = math.Sqrt(6/(nv*rho*nh*(nh*nh-1))) / (2 * math.Pi)
	}
	if nv > 1 {
		sPsiV = math.Sqrt(6/(nh*rho*nv*(nv*nv-1))) / (2 * math.Pi)
	}
	sth := math.Max(math.Sin(det.ThetaLCS), 1e-3)
	sTheta := sPsiV / c.DV / sth
	cph := math.Max(math.Abs(math.Cos(det.PhiLCS)), 1e-3)
	a := math.Cos(det.ThetaLCS) * math.Sin(det.PhiLCS)
	sy := sPsiH / c.DH
	sPhi := math.Sqrt(sy*sy+a*a*sTheta*sTheta) / (sth * cph)
	det.SigAz = min(math.Max(c.SigmaFactorA*sPhi, c.FloorA), math.Pi)
	det.SigZen = min(math.Max(c.SigmaFactorA*sTheta, c.FloorA), math.Pi/2)
	return det
}

// refine improves the fractional position (r, d) of a target by Gauss-
// Newton iterations of the least squares fit of its response to every
// element's map: X_u = a_u P + a_u dr dP/dr + a_u dd dP/dd, the derivatives
// by differences of the exact response. It returns the position, the
// response there and its amplitudes.
func (m *cleanMask) refine(c Config, X [][][]complex64, r, d float64, iters int) (float64, float64, [][]complex64, []complex128) {
	const h = 0.02
	for range iters {
		P0 := m.unit(c, r, m.rangeTransforms(r), d)
		Pr := m.unit(c, r+h, m.rangeTransforms(r+h), d)
		Pd := m.unit(c, r, m.rangeTransforms(r), d+h)
		basis := [3][][]complex64{P0, Pr, Pd}
		// the regressors P0, (Pr - P0) / h, (Pd - P0) / h and their Gram matrix
		reg := func(q, i, j int) complex128 {
			switch q {
			case 0:
				return complex128(P0[i][j])
			default:
				return (complex128(basis[q][i][j]) - complex128(P0[i][j])) / h
			}
		}
		var G [3][3]complex128
		for i := range P0 {
			for j := range P0[i] {
				v := [3]complex128{reg(0, i, j), reg(1, i, j), reg(2, i, j)}
				for a := range 3 {
					for b := range 3 {
						G[a][b] += cmplx.Conj(v[a]) * v[b]
					}
				}
			}
		}
		var num, den, numD float64
		for u := range X {
			var rhs [3]complex128
			for i := range P0 {
				for j := range P0[i] {
					x := complex128(X[u][i][j])
					for q := range 3 {
						rhs[q] += cmplx.Conj(reg(q, i, j)) * x
					}
				}
			}
			sol, ok := solve3(G, rhs)
			if !ok {
				continue
			}
			// b = a dr, c = a dd
			num += real(cmplx.Conj(sol[0]) * sol[1])
			numD += real(cmplx.Conj(sol[0]) * sol[2])
			den += real(sol[0])*real(sol[0]) + imag(sol[0])*imag(sol[0])
		}
		if den == 0 {
			break
		}
		dr := math.Max(-0.5, math.Min(0.5, num/den))
		dd := math.Max(-0.5, math.Min(0.5, numD/den))
		r, d = r+dr, d+dd
		if math.Abs(dr) < 1e-3 && math.Abs(dd) < 1e-3 {
			break
		}
	}
	P := m.unit(c, r, m.rangeTransforms(r), d)
	a, _ := fitAll(X, P)
	return r, d, P, a
}

// solve3 solves the 3 x 3 linear system G x = b (Gaussian elimination
// with partial pivoting).
func solve3(G [3][3]complex128, b [3]complex128) ([3]complex128, bool) {
	A := G
	for col := range 3 {
		piv := col
		for r := col + 1; r < 3; r++ {
			if cmplx.Abs(A[r][col]) > cmplx.Abs(A[piv][col]) {
				piv = r
			}
		}
		if cmplx.Abs(A[piv][col]) < 1e-300 {
			return b, false
		}
		A[col], A[piv] = A[piv], A[col]
		b[col], b[piv] = b[piv], b[col]
		for r := col + 1; r < 3; r++ {
			f := A[r][col] / A[col][col]
			for k := col; k < 3; k++ {
				A[r][k] -= f * A[col][k]
			}
			b[r] -= f * b[col]
		}
	}
	var x [3]complex128
	for r := 2; r >= 0; r-- {
		s := b[r]
		for k := r + 1; k < 3; k++ {
			s -= A[r][k] * x[k]
		}
		x[r] = s / A[r][r]
	}
	return x, true
}
