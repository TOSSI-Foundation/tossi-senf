// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package radar

import (
	"math"
	"math/rand/v2"
	"sync"

	"github.com/Shiva-Marshall/tossi-senf/internal/geo"
	"github.com/Shiva-Marshall/tossi-senf/internal/stat"
)

// Detection is one CFAR detection with its estimates (docs/senf-math.md 7.6
// and 7.8). Angles are GCS (azimuth counter clockwise from North, zenith
// from the vertical, 1.5); LCS angles are kept for tests.
type Detection struct {
	RangeBin, DopplerBin       float64 // refined bins; Doppler bin in [-O/2, O/2)
	Range, Vr                  float64
	PhiLCS, ThetaLCS           float64
	Az, Zen                    float64
	SNR                        float64 // post processing SNR per element, linear
	SigR, SigVr, SigAz, SigZen float64
	power                      float64 // map power of the cell
}

// Cube holds the slow time range profiles of one CPI: X[u][n][o], first
// the range profile r, then after Doppler processing the range-Doppler map
// with the Doppler bin index o' = nu + O/2.
type Cube struct {
	U, NBins, O int
	X           [][][]complex64
	// Static is the power the slow time mean removal took out of each range
	// bin, in the units of the detection map: sum over elements of
	// |mean|^2 (sum of the Doppler window)^2 (set by Doppler)
	Static []float64
}

// RangeBins returns the FFT length over subcarriers and the number of
// range bins kept (R <= RMax).
func (c Config) RangeBins() (nr, nmax int) {
	nr = NextPow2(c.NSC) * max(1, c.RangeOversample)
	// bins up to RMax are tested; the CFAR window needs GuardR + TrainR more
	nmax = int(2*c.RMax*float64(nr)*c.SCS()/geo.SpeedOfLight) + 1 + c.GuardR + c.TrainR
	return nr, min(nmax, nr)
}

// RangeBin returns the range of bin n.
func (c Config) RangeBin(n float64) float64 {
	nr, _ := c.RangeBins()
	return n * geo.SpeedOfLight / (2 * float64(nr) * c.SCS())
}

// chunks is the number of element groups processed in parallel; fixed so
// that the random streams, and so the results, do not depend on the number
// of CPUs.
const chunks = 16

// Measure synthesizes one CPI of echoes of the targets at the TRP and
// returns the range profiles (steps 1 to 3 of docs/senf-math.md 7.6).
func (c Config) Measure(t TRP, targets []Target, rng *rand.Rand) *Cube {
	nr, nmax := c.RangeBins()
	nu := c.NH * c.NV
	cube := &Cube{U: nu, NBins: nmax, O: c.Occasions, X: make([][][]complex64, nu)}
	for u := range cube.X {
		cube.X[u] = make([][]complex64, nmax)
		for n := range cube.X[u] {
			cube.X[u][n] = make([]complex64, c.Occasions)
		}
	}
	type occ struct {
		syms        []symbol
		echo, steer [][][]complex128
	}
	occs := make([]occ, c.Occasions)
	for o := range occs {
		occs[o].syms, occs[o].echo, occs[o].steer = c.occasionEchoes(t, targets, o)
	}
	w := Hann(c.NSC)
	var wg sync.WaitGroup
	for ch := 0; ch < chunks; ch++ {
		r := rand.New(rand.NewPCG(rng.Uint64(), rng.Uint64()))
		wg.Add(1)
		go func() {
			defer wg.Done()
			f := NewFFT(nr)
			g := make([]complex128, nr)
			y := make([][]complex128, c.Symbols)
			for u := ch; u < nu; u += chunks {
				for o := range occs {
					oc := occs[o]
					for i, s := range oc.syms {
						if len(y[i]) != len(s.a) {
							y[i] = make([]complex128, len(s.a))
						}
					}
					c.receive(u, oc.echo, oc.steer, y, r)
					c.rangeProfile(oc.syms, y, w, f, g)
					row := cube.X[u]
					for n := 0; n < nmax; n++ {
						row[n][o] = complex64(g[n])
					}
				}
			}
		}()
	}
	wg.Wait()
	return cube
}

// rangeProfile runs steps 1 to 3 on what one element received in one
// occasion (y[i][j]) into g (length N_R): the LS estimate (|a| = 1 for the
// QPSK PRS, kept general), destaggering, the Hann window and the IFFT.
func (c Config) rangeProfile(syms []symbol, y [][]complex128, w []float64, f *FFT, g []complex128) {
	clear(g)
	for i, s := range syms {
		for j, a := range s.a {
			k := s.first + j*c.Comb
			g[k] = y[i][j] * complex(real(a)*w[k], -imag(a)*w[k]) / complex(real(a)*real(a)+imag(a)*imag(a), 0)
		}
	}
	f.Inverse(g)
}

// MeasureFrom builds the cube from given received values y[o][u][i][j]
// (used by the tests to run the chain on oracle data).
func (c Config) MeasureFrom(y [][][][]complex128) *Cube {
	nr, nmax := c.RangeBins()
	nu := c.NH * c.NV
	cube := &Cube{U: nu, NBins: nmax, O: c.Occasions, X: make([][][]complex64, nu)}
	for u := range cube.X {
		cube.X[u] = make([][]complex64, nmax)
		for n := range cube.X[u] {
			cube.X[u][n] = make([]complex64, c.Occasions)
		}
	}
	f := NewFFT(nr)
	w := Hann(c.NSC)
	g := make([]complex128, nr)
	for o := range y {
		syms := c.occasion(o)
		for u := 0; u < nu; u++ {
			c.rangeProfile(syms, y[o][u], w, f, g)
			for n := 0; n < nmax; n++ {
				cube.X[u][n][o] = complex64(g[n])
			}
		}
	}
	return cube
}

// Doppler removes the slow time mean and runs the windowed Doppler FFT in
// place (steps 4 and 5), and returns the detection map P[n][o'] (step 6).
func (c Config) Doppler(cube *Cube) [][]float64 {
	o := cube.O
	w := Hann(o)
	ws := 0.0
	for _, v := range w {
		ws += v
	}
	cube.Static = make([]float64, cube.NBins)
	parts := make([][][]float64, chunks)
	statics := make([][]float64, chunks)
	var wg sync.WaitGroup
	for ch := 0; ch < chunks; ch++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f := NewFFT(o)
			buf := make([]complex128, o)
			p := make([][]float64, cube.NBins)
			for n := range p {
				p[n] = make([]float64, o)
			}
			st := make([]float64, cube.NBins)
			for u := ch; u < cube.U; u += chunks {
				for n := 0; n < cube.NBins; n++ {
					row := cube.X[u][n]
					var mean complex128
					for _, v := range row {
						mean += complex128(v)
					}
					mean /= complex(float64(o), 0)
					st[n] += (real(mean)*real(mean) + imag(mean)*imag(mean)) * ws * ws
					for i, v := range row {
						buf[i] = (complex128(v) - mean) * complex(w[i], 0)
					}
					f.Forward(buf)
					// fftshift: o' = nu + O/2
					for i := 0; i < o; i++ {
						v := buf[(i+o/2)%o]
						row[i] = complex64(v)
						p[n][i] += real(v)*real(v) + imag(v)*imag(v)
					}
				}
			}
			parts[ch], statics[ch] = p, st
		}()
	}
	wg.Wait()
	p := parts[0]
	for ch := 1; ch < chunks; ch++ {
		for n := range p {
			for i := range p[n] {
				p[n][i] += parts[ch][n][i]
			}
		}
	}
	for ch := 0; ch < chunks; ch++ {
		for n, v := range statics[ch] {
			cube.Static[n] += v
		}
	}
	return p
}

// cell is a CFAR detection before refinement.
type cell struct {
	n, d  int
	noise float64 // mean noise power of a cell, from the training cells
}

// Notch is the half width, in Doppler bins, of the zero Doppler notch the
// slow time mean removal leaves after the window (step 4): those bins are
// neither tested nor used for training (docs/senf-math.md 7.6 step 7).
const Notch = 1

// CFAR runs the 2D cell averaging CFAR with local maximum suppression on P
// (step 7, threshold of 7.7). The Doppler axis wraps; range cells whose
// window leaves the map are not tested; the notch bins are skipped and the
// training average uses the cells left, with alpha for their number.
func (c Config) CFAR(p [][]float64, u int) []cell {
	nb, o := len(p), len(p[0])
	er, ed := c.GuardR+c.TrainR, c.GuardD+c.TrainD
	inNotch := func(d int) bool { return d >= o/2-Notch && d <= o/2+Notch }
	// summed area tables of the valid cells' power and of their count, over
	// range x circularly extended Doppler
	w := o + 2*ed
	sat := make([][]float64, nb+1)
	cnt := make([][]float64, nb+1)
	for i := range sat {
		sat[i] = make([]float64, w+1)
		cnt[i] = make([]float64, w+1)
	}
	for n := 0; n < nb; n++ {
		for j := 0; j < w; j++ {
			d := ((j-ed)%o + o) % o
			v, k := p[n][d], 1.0
			if inNotch(d) {
				v, k = 0, 0
			}
			sat[n+1][j+1] = v + sat[n][j+1] + sat[n+1][j] - sat[n][j]
			cnt[n+1][j+1] = k + cnt[n][j+1] + cnt[n+1][j] - cnt[n][j]
		}
	}
	box := func(t [][]float64, n0, n1, d0, d1 int) float64 { // inclusive, d in extended coordinates
		return t[n1+1][d1+1] - t[n0][d1+1] - t[n1+1][d0] + t[n0][d0]
	}
	alphas := map[int]float64{}
	var out []cell
	for n := er; n < nb-er; n++ {
		for d := 0; d < o; d++ {
			if inNotch(d) {
				continue
			}
			v := p[n][d]
			if !c.NoLocalMax && !localMax(p, n, d) {
				continue
			}
			de := d + ed
			s := box(sat, n-er, n+er, de-ed, de+ed) - box(sat, n-c.GuardR, n+c.GuardR, de-c.GuardD, de+c.GuardD)
			m := int(math.Round(box(cnt, n-er, n+er, de-ed, de+ed) - box(cnt, n-c.GuardR, n+c.GuardR, de-c.GuardD, de+c.GuardD)))
			if m < 1 {
				continue
			}
			alpha, ok := alphas[m]
			if !ok {
				alpha = stat.CAThreshold(c.PFA, m, u)
				alphas[m] = alpha
			}
			if v > alpha/float64(m)*s {
				out = append(out, cell{n: n, d: d, noise: s / float64(m)})
			}
		}
	}
	return out
}

func localMax(p [][]float64, n, d int) bool {
	o := len(p[0])
	v := p[n][d]
	for dn := -1; dn <= 1; dn++ {
		if n+dn < 0 || n+dn >= len(p) {
			continue
		}
		for dd := -1; dd <= 1; dd++ {
			if (dn != 0 || dd != 0) && p[n+dn][(d+dd+o)%o] > v {
				return false
			}
		}
	}
	return true
}

// interp is the three point Gaussian interpolation of step 8: the offset
// of the peak from the middle sample, from powers in dB.
func interp(a, b, c float64) float64 {
	la, lb, lc := 10*math.Log10(a), 10*math.Log10(b), 10*math.Log10(c)
	den := la - 2*lb + lc
	if den >= 0 || math.IsNaN(den) {
		return 0
	}
	d := (la - lc) / (2 * den)
	return math.Max(-0.5, math.Min(0.5, d))
}

// AngleFFT is the zero padded size of the 2D angle FFT (step 9).
const AngleFFT = 128

// Angles estimates the LCS direction from the snapshot s[u], u = n_v NH +
// n_h (step 9).
func (c Config) Angles(s []complex128) (phi, theta float64) {
	const na = AngleFFT
	grid := make([][]complex128, na)
	for q := range grid {
		grid[q] = make([]complex128, na)
	}
	for nv := 0; nv < c.NV; nv++ {
		for nh := 0; nh < c.NH; nh++ {
			grid[nv][nh] = s[nv*c.NH+nh]
		}
	}
	f := NewFFT(na)
	for q := 0; q < c.NV; q++ {
		f.Forward(grid[q])
	}
	col := make([]complex128, na)
	pw := make([][]float64, na)
	for q := range pw {
		pw[q] = make([]float64, na)
	}
	for ph := 0; ph < na; ph++ {
		for q := 0; q < na; q++ {
			col[q] = grid[q][ph]
		}
		f.Forward(col)
		for q := 0; q < na; q++ {
			pw[q][ph] = real(col[q])*real(col[q]) + imag(col[q])*imag(col[q])
		}
	}
	bq, bp := 0, 0
	for q := 0; q < na; q++ {
		for ph := 0; ph < na; ph++ {
			if pw[q][ph] > pw[bq][bp] {
				bq, bp = q, ph
			}
		}
	}
	dp := interp(pw[bq][(bp+na-1)%na], pw[bq][bp], pw[bq][(bp+1)%na])
	dq := interp(pw[(bq+na-1)%na][bp], pw[bq][bp], pw[(bq+1)%na][bp])
	psiH := geo.Wrap((float64(bp)+dp)/na, 1)
	psiV := geo.Wrap((float64(bq)+dq)/na, 1)
	ry := math.Max(-1, math.Min(1, psiH/c.DH))
	rz := math.Max(-1, math.Min(1, psiV/c.DV))
	theta = math.Acos(rz)
	st := math.Sin(theta)
	if st < 1e-9 {
		return 0, theta
	}
	return math.Asin(math.Max(-1, math.Min(1, ry/st))), theta
}

// Detect runs steps 4 to 9 and the uncertainties of 7.8 on a measured
// cube.
func (c Config) Detect(t TRP, cube *Cube) []Detection {
	p := c.Doppler(cube)
	cells := c.CFAR(p, cube.U)
	nr, _ := c.RangeBins()
	o := cube.O
	lam := c.Lambda()
	df := c.SCS()
	nsc := float64(c.NSC)
	oo := float64(o)
	binR := geo.SpeedOfLight / (2 * float64(nr) * df)
	out := make([]Detection, 0, len(cells))
	snap := make([]complex128, cube.U)
	for _, k := range cells {
		v := p[k.n][k.d]
		rho := v/k.noise - 1
		if rho <= 0 {
			continue
		}
		dn := interp(p[k.n-1][k.d], v, p[k.n+1][k.d])
		dd := interp(p[k.n][(k.d+o-1)%o], v, p[k.n][(k.d+1)%o])
		det := Detection{RangeBin: float64(k.n) + dn, DopplerBin: float64(k.d-o/2) + dd, SNR: rho, power: v}
		det.Range = det.RangeBin * binR
		det.Vr = geo.Wrap(-lam*det.DopplerBin/(2*oo*c.Trs()), c.Period())
		for u := range snap {
			snap[u] = complex128(cube.X[u][k.n][k.d])
		}
		det.PhiLCS, det.ThetaLCS = c.Angles(snap)
		det.Az, det.Zen, _ = geo.Angles(t.Orient.LCSToENU(det.PhiLCS, det.ThetaLCS))
		// 7.8
		u := float64(cube.U)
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
		out = append(out, det)
	}
	// strongest map cell per range bin over every Doppler bin, the notch
	// included (a target near zero velocity is not tested but its
	// sidelobes are)
	peak := make([]float64, len(p))
	for n, row := range p {
		for _, v := range row {
			peak[n] = math.Max(peak[n], v)
		}
		peak[n] = math.Max(peak[n], cube.Static[n])
	}
	return c.blank(out, peak, binR)
}

// blank applies the sidelobe suppression of Config.SidelobeDB: a detection
// is dropped when a stronger detection, or any map cell or removed static
// power (peak, per range bin) at least SidelobeDB stronger, lies within
// SidelobeRange. A slow target in or near the zero Doppler notch is not
// detected but leaves residual peaks around it in range, over Doppler.
func (c Config) blank(dets []Detection, static []float64, binR float64) []Detection {
	if c.SidelobeDB <= 0 || len(dets) == 0 {
		return dets
	}
	f := math.Pow(10, c.SidelobeDB/10)
	out := dets[:0:0]
	for i, d := range dets {
		weak := false
		for j, e := range dets {
			if i != j && e.SNR >= f*d.SNR && math.Abs(e.Range-d.Range) <= c.SidelobeRange {
				weak = true
				break
			}
			if i != j && c.SidelobeBeamDB > 0 && e.SNR >= math.Pow(10, c.SidelobeBeamDB/10)*d.SNR &&
				math.Abs(e.DopplerBin-d.DopplerBin) <= 1 && sameBeam(d, e, c.SidelobeBeamDeg) {
				weak = true
				break
			}
		}
		if !weak && c.TDDPeriod > 0 && tddGhost(c, d, dets, binR) {
			weak = true
		}
		lo := max(0, int(math.Floor((d.Range-c.SidelobeRange)/binR)))
		hi := min(len(static)-1, int(math.Ceil((d.Range+c.SidelobeRange)/binR)))
		for n := lo; n <= hi && !weak; n++ {
			if static[n] >= f*d.power {
				weak = true
			}
		}
		if !weak {
			out = append(out, d)
		}
	}
	return out
}

// tddGhost reports whether d is a TDD copy of a stronger detection: the
// uplink part of a TDD pattern of period T carries no downlink, which
// gates the slow time and puts copies of every target at Doppler offsets
// of k / T (k = 1, 2, ...; 16 m/s per k for 2.5 ms at 3.75 GHz), a few dB
// down. A detection within 1.5 range bins of a stronger one and within 1.5
// Doppler bins of such an offset is dropped. A real second object at that
// range and exactly that velocity difference is lost too.
func tddGhost(c Config, d Detection, dets []Detection, binR float64) bool {
	o := float64(c.Occasions)
	step := o * c.SlowTime / c.TDDPeriod // Doppler bins per k
	for _, e := range dets {
		if e.SNR <= d.SNR || math.Abs(e.Range-d.Range) > 1.5*binR {
			continue
		}
		dd := math.Mod(d.DopplerBin-e.DopplerBin+1.5*o, o) - o/2
		k := math.Round(dd / step)
		if k != 0 && math.Abs(dd-k*step) <= 1.5 {
			return true
		}
	}
	return false
}

// sameBeam reports whether two detections are within deg degrees of each
// other in direction (angle between their unit vectors; Az and Zen are in
// radians).
func sameBeam(a, b Detection, deg float64) bool {
	ua := [3]float64{math.Sin(a.Zen) * math.Cos(a.Az), math.Sin(a.Zen) * math.Sin(a.Az), math.Cos(a.Zen)}
	ub := [3]float64{math.Sin(b.Zen) * math.Cos(b.Az), math.Sin(b.Zen) * math.Sin(b.Az), math.Cos(b.Zen)}
	return ua[0]*ub[0]+ua[1]*ub[1]+ua[2]*ub[2] >= math.Cos(deg*math.Pi/180)
}

// Sense measures one CPI and returns the detections.
func (c Config) Sense(t TRP, targets []Target, rng *rand.Rand) []Detection {
	return c.Detect(t, c.Measure(t, targets, rng))
}
