// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package radar

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"math/cmplx"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/Shiva-Marshall/tossi-senf/internal/geo"
)

// The lab: SENF_LAB=<tapdump directory> go test -run TestLab -v ./internal/radar
// runs the monostatic chain on CPIs recorded from the gNB's tap (tools/tapdump)
// and compares what it finds with the truth beside them (../truth.jsonl, the
// emulator's) and with the point response predicted from the resource grid.

type labWindow struct {
	File    string `json:"file"`
	From    uint64 `json:"from"`
	Samples int    `json:"samples"`
	RXPorts int    `json:"rx_ports"`
}

type labTruth struct {
	T     float64   `json:"t"`
	Range []float64 `json:"range"`
	Vr    []float64 `json:"vr"`
	Az    []float64 `json:"az"`
	Zen   []float64 `json:"zen"`
}

func labLoad(t *testing.T, dir string) (fs float64, first uint64, ws []labWindow, truth []labTruth) {
	var meta struct {
		Srate   float64     `json:"srate_hz"`
		First   uint64      `json:"first_rx_ts"`
		Windows []labWindow `json:"windows"`
	}
	b, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &meta); err != nil {
		t.Fatal(err)
	}
	tf, err := os.ReadFile(filepath.Join(dir, "..", "truth.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytesReader(tf))
	for dec.More() {
		var x labTruth
		if err := dec.Decode(&x); err != nil {
			t.Fatal(err)
		}
		truth = append(truth, x)
	}
	return meta.Srate, meta.First, meta.Windows, truth
}

func labChannels(t *testing.T, dir string, w labWindow) (tx []complex64, rx [][]complex64) {
	b, err := os.ReadFile(filepath.Join(dir, w.File))
	if err != nil {
		t.Fatal(err)
	}
	ch := func(i int) []complex64 {
		out := make([]complex64, w.Samples)
		o := i * 8 * w.Samples
		for k := range out {
			out[k] = complex(math.Float32frombits(binary.LittleEndian.Uint32(b[o+8*k:])), math.Float32frombits(binary.LittleEndian.Uint32(b[o+8*k+4:])))
		}
		return out
	}
	tx = ch(0)
	for u := range w.RXPorts {
		rx = append(rx, ch(1+u))
	}
	return tx, rx
}

// labCube is SenseMono up to the cube (the same steps), with the RE masks.
func labCube(c Config, g Grid, tx []complex64, rx [][]complex64, off int) (*Cube, [][]bool, []float64) {
	o := c.Occasions
	f3 := NewFFT3(g.N)
	buf := make([]complex128, g.N)
	X := make([][]complex128, o)
	mean := 0.0
	for l := range X {
		X[l] = g.Demod(f3, tx, off, l, buf)
		for _, v := range X[l] {
			mean += real(v)*real(v) + imag(v)*imag(v)
		}
	}
	mean /= float64(o * g.NSC)
	used := make([][]bool, o)
	for l := range X {
		used[l] = make([]bool, g.NSC)
		for k, v := range X[l] {
			used[l][k] = real(v)*real(v)+imag(v)*imag(v) > 1e-4*mean
		}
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
	cube := &Cube{U: len(rx), NBins: nmax, O: o, X: make([][][]complex64, len(rx))}
	for u := range rx {
		H := make([][]complex128, o)
		for l := range H {
			if norm[l] == 0 {
				continue
			}
			Y := g.Demod(f3, rx[u], off, l, buf)
			H[l] = make([]complex128, g.NSC)
			for k := range Y {
				if used[l][k] {
					H[l][k] = Y[k] / X[l][k]
				}
			}
		}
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
		gb := make([]complex128, nr)
		for l := range H {
			if H[l] == nil {
				continue
			}
			clear(gb)
			for k := range H[l] {
				gb[k] = H[l][k] * complex(w[k], 0)
			}
			f.Inverse(gb)
			for n := 0; n < nmax; n++ {
				cube.X[u][n][l] = complex64(gb[n] * complex(norm[l], 0))
			}
		}
	}
	fillGaps(cube, norm)
	return cube, used, norm
}

// peaks lists the local maxima of v (power) at least floorDB below its
// maximum, as (index, dB relative to the maximum), strongest first.
func peaks(v []float64, floorDB float64, circular bool) [][2]float64 {
	mx := 0.0
	for _, x := range v {
		mx = math.Max(mx, x)
	}
	var out [][2]float64
	n := len(v)
	for i := range v {
		l, r := i-1, i+1
		if circular {
			l, r = (i+n-1)%n, (i+1)%n
		} else if l < 0 || r >= n {
			continue
		}
		if v[i] > v[l] && v[i] >= v[r] && v[i] > 0 {
			db := 10 * math.Log10(v[i]/mx)
			if db >= -floorDB {
				out = append(out, [2]float64{float64(i), db})
			}
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a][1] > out[b][1] })
	return out
}

func TestLab(t *testing.T) {
	dir := os.Getenv("SENF_LAB")
	if dir == "" {
		t.Skip("SENF_LAB not set")
	}
	fs, first, ws, truth := labLoad(t, dir)
	g := GridMu(fs, 1, 51)
	c := MonoBaseline()
	c.NH, c.NV = 2, 2
	trp := TRP{Orient: geo.Orientation{Bearing: 0}}
	labTot.cpis, labTot.hits, labTot.fa, labTot.drones = 0, 0, 0, 0
	defer func() {
		t.Logf("TOTAL %d CPIs: drones detected %d of %d (%.1f %%), false detections %d (%.1f per CPI)",
			labTot.cpis, labTot.hits, labTot.drones, 100*float64(labTot.hits)/float64(max(1, labTot.drones)), labTot.fa, float64(labTot.fa)/float64(max(1, labTot.cpis)))
	}()
	nr, _ := c.RangeBins()
	binR := geo.SpeedOfLight / (2 * float64(nr) * c.SCS())
	o := c.Occasions
	binV := c.Lambda() / (2 * float64(o) * c.Trs())
	t.Logf("grid N %d NSC %d, range bin %.2f m (nr %d), Doppler bin %.3f m/s (%d symbols)", g.N, g.NSC, binR, nr, binV, o)

	for wi, w := range ws {
		tx, rx := labChannels(t, dir, w)
		off := g.FindOffset(tx)
		if os.Getenv("SENF_LAB_SFNOFF") != "" {
			hs := int64(g.HalfSubframe())
			off = int(((labSFN0(t, dir)-int64(w.From))%hs + hs) % hs)
		}
		dets, err := c.SenseMono(g, tx, rx, off, 0, trp)
		if err != nil {
			t.Fatal(err)
		}
		centre := float64(w.From+uint64(off+g.SymbolStart(o/2))-first) / fs
		i := sort.Search(len(truth), func(i int) bool { return truth[i].T > centre }) - 1
		tr := truth[max(i, 0)]
		t.Logf("CPI %d centre %.3f s: %d detections; truth r %v vr %v az %v zen %v", wi, centre, len(dets), tr.Range, tr.Vr, tr.Az, tr.Zen)
		hit := make([]bool, len(tr.Range))
		fa := 0
		for _, d := range dets {
			ok := false
			for j := range tr.Range {
				if math.Abs(d.Range-tr.Range[j]) < 4 && math.Abs(d.Vr-tr.Vr[j]) < 1 {
					hit[j], ok = true, true
				}
			}
			if !ok {
				fa++
			}
		}
		nh := 0
		for _, h := range hit {
			if h {
				nh++
			}
		}
		labTot.cpis++
		labTot.hits += nh
		labTot.fa += fa
		labTot.drones += len(hit)
		{
			_, used, norm := labCube(c, g, tx, rx, off)
			hist := map[int]int{}
			for l := range used {
				if norm[l] == 0 {
					continue
				}
				n := 0
				for _, u := range used[l] {
					if u {
						n++
					}
				}
				hist[n]++
			}
			t.Logf("   subcarriers per kept symbol (count: symbols): %v", hist)
		}

		if fmt.Sprint(wi) != os.Getenv("SENF_LAB_CPI") && !(os.Getenv("SENF_LAB_CPI") == "" && wi == 7) {
			continue
		}
		for _, d := range dets {
			t.Logf("   det r %.1f vr %.2f az %.1f zen %.1f SNR %.1f dB", d.Range, d.Vr, d.Az/Deg, d.Zen/Deg, 10*math.Log10(d.SNR))
		}
		cube, used, norm := labCube(c, g, tx, rx, off)
		// residual of the leakage (range bins 0..2) per symbol after static removal
		{
			res := make([]float64, o)
			for l := range res {
				for u := range cube.X {
					for n := 0; n < 3; n++ {
						v := cube.X[u][n][l]
						res[l] += float64(real(v)*real(v) + imag(v)*imag(v))
					}
				}
			}
			var srt []float64
			for _, v := range res {
				if v > 0 {
					srt = append(srt, v)
				}
			}
			sort.Float64s(srt)
			med := srt[len(srt)/2]
			var big []string
			for l, v := range res {
				if v > 100*med {
					nu := 0
					for _, x := range used[l] {
						if x {
							nu++
						}
					}
					big = append(big, fmtf("%d(%+.0f dB, %d sc, norm %.1f)", l, 10*math.Log10(v/med), nu, norm[l]))
				}
			}
			t.Logf("symbols with leakage residual > 20 dB over the median: %v", big)
		}
		// the subcarrier set and the symbols
		kset, kept, comb, dropped := 0, 0, 0, 0
		for l := range used {
			n := 0
			for _, u := range used[l] {
				if u {
					n++
				}
			}
			switch {
			case norm[l] == 0:
				dropped++
			case n < 400:
				comb++
				kept++
			default:
				kept++
				kset = max(kset, n)
			}
		}
		var gaps []int
		var full []bool
		best := -1
		for l := range used {
			if norm[l] != 0 {
				n := 0
				for _, u := range used[l] {
					if u {
						n++
					}
				}
				if n > best {
					best, full = n, used[l]
				}
			}
		}
		kset = best
		var runs []string
		for k := 0; k < len(full); {
			if !full[k] {
				k++
				continue
			}
			j := k
			for j < len(full) && full[j] {
				j++
			}
			runs = append(runs, fmtf("%d-%d", k, j-1))
			k = j
		}
		t.Logf("the widest kept set: %d subcarriers in runs %v", best, runs)
		for k, u := range full {
			if !u {
				gaps = append(gaps, k)
			}
		}
		t.Logf("symbols: %d kept (%d comb), %d dropped; subcarrier set %d of %d, gaps at %v", kept, comb, dropped, kset, g.NSC, gaps)
		var pattern []byte
		for l := 0; l < 140; l++ {
			switch {
			case norm[l] == 0:
				pattern = append(pattern, '.')
			default:
				pattern = append(pattern, 'D')
			}
		}
		t.Logf("first 140 symbols (D kept, . dropped): %s", pattern)

		// predicted range response: |IFFT(w 1_K)|^2
		wn := Hann(g.NSC)
		rb := make([]complex128, nr)
		for k, u := range full {
			if u {
				rb[k] = complex(wn[k], 0)
			}
		}
		NewFFT(nr).Inverse(rb)
		pr := make([]float64, nr)
		for n, v := range rb {
			pr[n] = real(v)*real(v) + imag(v)*imag(v)
		}
		var pp []string
		for _, q := range peaks(pr, 25, true)[:min(8, len(peaks(pr, 25, true)))] {
			d := q[0]
			if d > float64(nr/2) {
				d -= float64(nr)
			}
			pp = append(pp, fmtf("%+.0f m %.1f dB", d*binR, q[1]))
		}
		t.Logf("predicted range response (subcarrier set): %v", pp)

		// predicted Doppler response: the kept symbols (fillGaps applied: dropped
		// runs of up to 4 are interpolated, so count them as kept), Hann, mean removed
		mask := make([]float64, o)
		for l := range mask {
			if norm[l] != 0 {
				mask[l] = 1
			}
		}
		for l := 0; l < o; l++ { // fillGaps' rule
			if mask[l] != 0 {
				continue
			}
			p, q := l-1, l+1
			for p >= 0 && norm[p] == 0 {
				p--
			}
			for q < o && norm[q] == 0 {
				q++
			}
			if p >= 0 && q < o && q-p <= 5 {
				mask[l] = 1
			}
		}
		wd := Hann(o)
		db := make([]complex128, o)
		var m complex128
		for l := range db {
			m += complex(mask[l], 0)
		}
		m /= complex(float64(o), 0)
		for l := range db {
			db[l] = (complex(mask[l], 0) - m) * complex(wd[l], 0)
		}
		// the response to a target of Doppler bin 40 (not zero: the mean
		// removal would take a zero Doppler target)
		for l := range db {
			db[l] = complex(mask[l], 0) * cmplx.Exp(complex(0, 2*math.Pi*40*float64(l)/float64(o)))
		}
		var mm complex128
		for _, v := range db {
			mm += v
		}
		mm /= complex(float64(o), 0)
		for l := range db {
			db[l] = (db[l] - mm) * complex(wd[l], 0)
		}
		NewFFT(o).Forward(db)
		pd := make([]float64, o)
		for i, v := range db {
			pd[i] = real(v)*real(v) + imag(v)*imag(v)
		}
		var dp []string
		for _, q := range peaks(pd, 25, true)[:min(8, len(peaks(pd, 25, true)))] {
			d := q[0] - 40
			if d > float64(o/2) {
				d -= float64(o)
			}
			if d < -float64(o/2) {
				d += float64(o)
			}
			dp = append(dp, fmtf("%+.2f m/s %.1f dB", -d*binV, q[1]))
		}
		t.Logf("predicted Doppler response (kept symbols, TDD): %v", dp)

		// observed: the strongest cell outside the zero Doppler notch
		p := c.Doppler(cube)
		bn, bd, bv := 0, 0, 0.0
		for n := 3; n < len(p); n++ {
			for d := range p[n] {
				if abs(d-o/2) <= 2 {
					continue
				}
				if p[n][d] > bv {
					bn, bd, bv = n, d, p[n][d]
				}
			}
		}
		t.Logf("strongest cell: range %.1f m, vr %.2f m/s", float64(bn)*binR, -float64(bd-o/2)*binV)
		rc := make([]float64, len(p))
		for n := range p {
			rc[n] = p[n][bd]
		}
		var op []string
		for _, q := range peaks(rc, 25, false)[:min(10, len(peaks(rc, 25, false)))] {
			op = append(op, fmtf("%+.0f m %.1f dB", (q[0]-float64(bn))*binR, q[1]))
		}
		t.Logf("observed range cut at its Doppler: %v", op)
		var oq []string
		for _, q := range peaks(p[bn], 25, true)[:min(8, len(peaks(p[bn], 25, true)))] {
			oq = append(oq, fmtf("%+.2f m/s %.1f dB", -(q[0]-float64(bd))*binV, q[1]))
		}
		t.Logf("observed Doppler cut at its range: %v", oq)
	}
}

var labTot struct{ cpis, hits, fa, drones int }

func labSFN0(t *testing.T, dir string) int64 {
	b, _ := os.ReadFile(filepath.Join(dir, "index.json"))
	var meta struct {
		SFN0 int64 `json:"sfn0_radio_ts"`
	}
	_ = json.Unmarshal(b, &meta)
	return meta.SFN0
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func fmtf(f string, a ...any) string { return fmt.Sprintf(f, a...) }

func bytesReader(b []byte) *bytes.Reader { return bytes.NewReader(b) }

// TestLabSelect traces selectREs on one recorded CPI (SENF_LAB, SENF_LAB_CPI).
func TestLabSelect(t *testing.T) {
	dir := os.Getenv("SENF_LAB")
	if dir == "" {
		t.Skip("SENF_LAB not set")
	}
	fs, _, ws, _ := labLoad(t, dir)
	g := GridMu(fs, 1, 51)
	c := MonoBaseline()
	var ci int
	fmt.Sscan(os.Getenv("SENF_LAB_CPI"), &ci)
	tx, _ := labChannels(t, dir, ws[ci])
	off := g.FindOffset(tx)
	o := c.Occasions
	f3 := NewFFT3(g.N)
	buf := make([]complex128, g.N)
	X := make([][]complex128, o)
	mean := 0.0
	for l := range X {
		X[l] = g.Demod(f3, tx, off, l, buf)
		for _, v := range X[l] {
			mean += real(v)*real(v) + imag(v)*imag(v)
		}
	}
	mean /= float64(o * g.NSC)
	used := make([][]bool, o)
	nb := make([]int, o)
	for l := range X {
		used[l] = make([]bool, g.NSC)
		for k, v := range X[l] {
			used[l][k] = real(v)*real(v)+imag(v)*imag(v) > 1e-4*mean
			if used[l][k] {
				nb[l]++
			}
		}
	}
	before := make([][]bool, o)
	for l := range used {
		before[l] = append([]bool(nil), used[l]...)
	}
	selectREs(used, g.NSC)
	// K as selectREs builds it
	hist := map[int]int{}
	for _, n := range nb {
		hist[n]++
	}
	t.Logf("used REs per symbol before selectREs (count: symbols): %v", hist)
	for _, l := range []int{1, 2, 3, 43, 44, 113} {
		na := 0
		lo, hi := -1, -1
		for k, u := range before[l] {
			if u {
				if lo < 0 {
					lo = k
				}
				hi = k
			}
		}
		for _, u := range used[l] {
			if u {
				na++
			}
		}
		t.Logf("symbol %d: %d REs before (subcarriers %d..%d), %d after", l, nb[l], lo, hi, na)
	}
}

// TestLabLinear: per symbol, how well the received port 0 is the recorded
// transmitted symbol times one leakage gain (the leakage dominates), by
// the symbol's allocation (REs used before selectREs).
func TestLabLinear(t *testing.T) {
	dir := os.Getenv("SENF_LAB")
	if dir == "" {
		t.Skip("SENF_LAB not set")
	}
	fs, _, ws, _ := labLoad(t, dir)
	g := GridMu(fs, 1, 51)
	var ci int
	fmt.Sscan(os.Getenv("SENF_LAB_CPI"), &ci)
	tx, rx := labChannels(t, dir, ws[ci])
	off := g.FindOffset(tx)
	o := 512
	f3 := NewFFT3(g.N)
	buf := make([]complex128, g.N)
	type row struct {
		n       int
		gain    complex128
		err, pk float64
	}
	var rows []row
	var gs []complex128
	for l := 0; l < o; l++ {
		X := g.Demod(f3, tx, off, l, buf)
		n := 0
		var px float64
		for _, v := range X {
			px += real(v)*real(v) + imag(v)*imag(v)
		}
		for _, v := range X {
			if real(v)*real(v)+imag(v)*imag(v) > 1e-4*px/float64(len(X)) {
				n++
			}
		}
		s0 := off + g.SymbolStart(l)
		s1 := off + g.SymbolStart(l+1)
		var xy complex128
		var xx, pk float64
		for i := s0; i < s1; i++ {
			xy += complex128(rx[0][i]) * cmplx.Conj(complex128(tx[i]))
			xx += float64(real(tx[i])*real(tx[i]) + imag(tx[i])*imag(tx[i]))
			pk = math.Max(pk, math.Max(math.Abs(float64(real(tx[i]))), math.Abs(float64(imag(tx[i])))))
		}
		if xx == 0 {
			continue
		}
		gl := xy / complex(xx, 0)
		rows = append(rows, row{n: n, gain: gl, pk: pk})
		gs = append(gs, gl)
	}
	// median gain
	re := make([]float64, len(gs))
	im := make([]float64, len(gs))
	for i, v := range gs {
		re[i], im[i] = real(v), imag(v)
	}
	sort.Float64s(re)
	sort.Float64s(im)
	gm := complex(re[len(re)/2], im[len(im)/2])
	type agg struct {
		n       int
		dev, pk float64
	}
	byClass := map[string]*agg{}
	for _, r := range rows {
		cl := "narrow (<400 REs)"
		if r.n >= 400 {
			cl = "wide (>=400 REs)"
		}
		a := byClass[cl]
		if a == nil {
			a = &agg{}
			byClass[cl] = a
		}
		a.n++
		a.dev = math.Max(a.dev, cmplx.Abs(r.gain/gm-1))
		a.pk = math.Max(a.pk, r.pk)
	}
	for cl, a := range byClass {
		t.Logf("%s: %d symbols, worst |gain/median - 1| %.4f, TX peak %.4f of full scale", cl, a.n, a.dev, a.pk)
	}
}

// TestLabLeak: the leakage per symbol, mean of Y/X over the selected
// subcarriers (the static echoes, a few cycles across the band, average
// out), port 0, in time order with the symbol's allocation.
func TestLabLeak(t *testing.T) {
	dir := os.Getenv("SENF_LAB")
	if dir == "" {
		t.Skip("SENF_LAB not set")
	}
	fs, _, ws, _ := labLoad(t, dir)
	g := GridMu(fs, 1, 51)
	c := MonoBaseline()
	c.NH, c.NV = 2, 2
	var ci int
	fmt.Sscan(os.Getenv("SENF_LAB_CPI"), &ci)
	tx, rx := labChannels(t, dir, ws[ci])
	off := g.FindOffset(tx)
	if os.Getenv("SENF_LAB_SFNOFF") != "" {
		hs := int64(g.HalfSubframe())
		off = int(((labSFN0(t, dir)-int64(ws[ci].From))%hs + hs) % hs)
	}
	o := c.Occasions
	f3 := NewFFT3(g.N)
	buf := make([]complex128, g.N)
	X := make([][]complex128, o)
	nb := make([]int, o)
	mean := 0.0
	for l := range X {
		X[l] = g.Demod(f3, tx, off, l, buf)
		for _, v := range X[l] {
			mean += real(v)*real(v) + imag(v)*imag(v)
		}
	}
	mean /= float64(o * g.NSC)
	used := make([][]bool, o)
	for l := range X {
		used[l] = make([]bool, g.NSC)
		for k, v := range X[l] {
			used[l][k] = real(v)*real(v)+imag(v)*imag(v) > 1e-4*mean
			if used[l][k] {
				nb[l]++
			}
		}
	}
	selectREs(used, g.NSC)
	var hs []complex128
	type e struct {
		l, n int
		h    complex128
	}
	var es []e
	for l := range X {
		Y := g.Demod(f3, rx[0], off, l, make([]complex128, g.N))
		var s complex128
		m := 0
		for k, u := range used[l] {
			if u && k%2 == 0 { // even subcarriers: comb symbols too
				s += Y[k] / X[l][k]
				m++
			}
		}
		if m == 0 {
			continue
		}
		s /= complex(float64(m), 0)
		hs = append(hs, s)
		es = append(es, e{l, nb[l], s})
	}
	var ref complex128
	for _, h := range hs {
		ref += h
	}
	ref /= complex(float64(len(hs)), 0)
	var line []string
	worst := map[bool]float64{}
	for _, x := range es {
		d := cmplx.Abs(x.h/ref - 1)
		wide := x.n >= 400
		worst[wide] = math.Max(worst[wide], d)
		if d > 1e-3 && len(line) < 30 {
			line = append(line, fmtf("%d(%s %.4f)", x.l, map[bool]string{true: "W", false: "n"}[wide], d))
		}
	}
	t.Logf("leakage per symbol vs the CPI mean: worst wide %.5f, worst narrow %.5f", worst[true], worst[false])
	t.Logf("symbols off by > 0.1 %%: %v", line)
}

// TestLabResidual: inside one symbol (SENF_LAB_SYM), where the received
// port 0 departs from the leakage of the recorded transmitted samples.
func TestLabResidual(t *testing.T) {
	dir := os.Getenv("SENF_LAB")
	if dir == "" {
		t.Skip("SENF_LAB not set")
	}
	fs, _, ws, _ := labLoad(t, dir)
	g := GridMu(fs, 1, 51)
	var ci, sym int
	fmt.Sscan(os.Getenv("SENF_LAB_CPI"), &ci)
	fmt.Sscan(os.Getenv("SENF_LAB_SYM"), &sym)
	tx, rx := labChannels(t, dir, ws[ci])
	off := g.FindOffset(tx)
	if os.Getenv("SENF_LAB_SFNOFF") != "" {
		hs := int64(g.HalfSubframe())
		off = int(((labSFN0(t, dir)-int64(ws[ci].From))%hs + hs) % hs)
	}
	// the leakage gain from the whole window
	var xy complex128
	var xx float64
	for i := range tx {
		xy += complex128(rx[0][i]) * cmplx.Conj(complex128(tx[i]))
		xx += float64(real(tx[i])*real(tx[i]) + imag(tx[i])*imag(tx[i]))
	}
	gl := xy / complex(xx, 0)
	s0, s1 := off+g.SymbolStart(sym)-200, off+g.SymbolStart(sym+1)+200
	var runs []string
	in := false
	start := 0
	for i := s0; i < s1; i++ {
		r := cmplx.Abs(complex128(rx[0][i]) - gl*complex128(tx[i]))
		l := cmplx.Abs(gl * complex128(tx[i]))
		bad := r > 0.3*math.Max(l, 1e-3)
		if bad && !in {
			in, start = true, i
		}
		if !bad && in {
			in = false
			runs = append(runs, fmtf("%d..%d (%d)", start-off-g.SymbolStart(sym), i-off-g.SymbolStart(sym), i-start))
		}
	}
	t.Logf("symbol %d (samples %d..%d of the symbol incl. CP), leakage gain %.4f: runs where rx departs from the leakage by > 30 %%: %v",
		sym, 0, g.SymbolStart(sym+1)-g.SymbolStart(sym), cmplx.Abs(gl), runs)
	// TX and RX power along the symbol in blocks of 32
	var prof []string
	for i := s0; i < s1; i += 32 {
		var pt, pr float64
		for j := i; j < i+32 && j < s1; j++ {
			pt += float64(real(tx[j])*real(tx[j]) + imag(tx[j])*imag(tx[j]))
			pr += float64(real(rx[0][j])*real(rx[0][j]) + imag(rx[0][j])*imag(rx[0][j]))
		}
		prof = append(prof, fmtf("%d:%.1f/%.1f", i-off-g.SymbolStart(sym), 10*math.Log10(pt+1e-12), 10*math.Log10(pr+1e-12)))
	}
	t.Logf("TX/RX power (dB) per 32 samples from the symbol start: %v", prof)
}

// TestLabOffset: FindOffset against the true half subframe boundary (the
// gNB's SFN 0 reference in the tap), per recorded CPI.
func TestLabOffset(t *testing.T) {
	dir := os.Getenv("SENF_LAB")
	if dir == "" {
		t.Skip("SENF_LAB not set")
	}
	b, _ := os.ReadFile(filepath.Join(dir, "index.json"))
	var meta struct {
		Srate float64 `json:"srate_hz"`
		SFN0  int64   `json:"sfn0_radio_ts"`
		Known bool    `json:"sfn0_known"`
	}
	_ = json.Unmarshal(b, &meta)
	fs, _, ws, _ := labLoad(t, dir)
	g := GridMu(fs, 1, 51)
	hs := int64(g.HalfSubframe())
	var line []string
	for wi, w := range ws {
		tx, _ := labChannels(t, dir, w)
		off := g.FindOffset(tx)
		truth := ((meta.SFN0-int64(w.From))%hs + hs) % hs
		d := int64(off) - truth
		if d > hs/2 {
			d -= hs
		}
		if d < -hs/2 {
			d += hs
		}
		line = append(line, fmtf("%d:%+d", wi, d))
	}
	t.Logf("SFN0 known %v; FindOffset - true boundary (samples), per CPI: %v", meta.Known, line)
}

// TestLabREPower: the transmitted power of the REs of the kept set, by
// group of subcarriers, relative to the symbol's median used RE.
func TestLabREPower(t *testing.T) {
	dir := os.Getenv("SENF_LAB")
	if dir == "" {
		t.Skip("SENF_LAB not set")
	}
	fs, _, ws, _ := labLoad(t, dir)
	g := GridMu(fs, 1, 51)
	var ci int
	fmt.Sscan(os.Getenv("SENF_LAB_CPI"), &ci)
	tx, _ := labChannels(t, dir, ws[ci])
	hs := int64(g.HalfSubframe())
	off := int(((labSFN0(t, dir)-int64(ws[ci].From))%hs + hs) % hs)
	f3 := NewFFT3(g.N)
	buf := make([]complex128, g.N)
	groups := map[string][2]int{"5-49 every 4th": {5, 49}, "58-184": {58, 184}, "197-241 every 4th": {197, 241}, "252-286": {252, 286}}
	sum := map[string][]float64{}
	for l := 0; l < 512; l++ {
		X := g.Demod(f3, tx, off, l, buf)
		var ps []float64
		for _, v := range X {
			if p := real(v)*real(v) + imag(v)*imag(v); p > 0 {
				ps = append(ps, p)
			}
		}
		if len(ps) < 100 {
			continue
		}
		sort.Float64s(ps)
		med := ps[len(ps)*3/4]
		for name, r := range groups {
			var s float64
			n := 0
			for k := r[0]; k <= r[1]; k++ {
				if name[len(name)-3:] == "4th" && (k-r[0])%4 != 0 {
					continue
				}
				v := X[k]
				s += real(v)*real(v) + imag(v)*imag(v)
				n++
			}
			sum[name] = append(sum[name], 10*math.Log10(s/float64(n)/med+1e-30))
		}
	}
	for name, v := range sum {
		sort.Float64s(v)
		t.Logf("%-18s RE power re the symbol's upper quartile RE: median %.1f dB, p10 %.1f dB, p90 %.1f dB (%d symbols)", name, v[len(v)/2], v[len(v)/10], v[9*len(v)/10], len(v))
	}
}

// labBand keeps, of the common set selectREs left, its longest contiguous
// run [a, b] (comb symbols: its even subcarriers), and returns the band.
func labBand(used [][]bool, nsc int) (a, b int) {
	in := make([]bool, nsc)
	for _, u := range used {
		for k, v := range u {
			if v {
				in[k] = true
			}
		}
	}
	// comb symbols use only even subcarriers: count a subcarrier as in the
	// set when it or its even neighbour is
	set := make([]bool, nsc)
	for k := range set {
		set[k] = in[k] || (k%2 == 1 && in[k-1] && k+1 < nsc && in[k+1])
	}
	best := 0
	for k := 0; k < nsc; {
		if !set[k] {
			k++
			continue
		}
		j := k
		for j < nsc && set[j] {
			j++
		}
		if j-k > best {
			best, a, b = j-k, k, j-1
		}
		k = j
	}
	for _, u := range used {
		for k := range u {
			u[k] = u[k] && k >= a && k <= b
		}
	}
	return a, b
}

// labCubeVariant is labCube with the contiguous band and its own Hann window.
func labCubeVariant(c Config, g Grid, tx []complex64, rx [][]complex64, off int, band bool) *Cube {
	cube, _ := labCubeVariant2(c, g, tx, rx, off, band, false)
	return cube
}

// labCubeVariant2: with scale, the range transform is over the band only,
// its size NextPow2(band) x RangeOversample, and the returned config
// describes that band (NSC = band width), so that range bins, CFAR guard
// cells and uncertainties follow the band's resolution.
func labCubeVariant2(c Config, g Grid, tx []complex64, rx [][]complex64, off int, band, scale bool) (*Cube, Config) {
	o := c.Occasions
	f3 := NewFFT3(g.N)
	buf := make([]complex128, g.N)
	X := make([][]complex128, o)
	mean := 0.0
	for l := range X {
		X[l] = g.Demod(f3, tx, off, l, buf)
		for _, v := range X[l] {
			mean += real(v)*real(v) + imag(v)*imag(v)
		}
	}
	mean /= float64(o * g.NSC)
	used := make([][]bool, o)
	for l := range X {
		used[l] = make([]bool, g.NSC)
		for k, v := range X[l] {
			used[l][k] = real(v)*real(v)+imag(v)*imag(v) > 1e-4*mean
		}
	}
	selectREs(used, g.NSC)
	w := Hann(g.NSC)
	a0, b0 := 0, g.NSC-1
	if band {
		a, b := labBand(used, g.NSC)
		a0, b0 = a, b
		w = make([]float64, g.NSC)
		if b > a {
			hw := Hann(b - a + 1)
			copy(w[a:], hw)
		}
	}
	cd := c
	if scale {
		cd.NSC = b0 - a0 + 1
	}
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
	nr, nmax := cd.RangeBins()
	cube := &Cube{U: len(rx), NBins: nmax, O: o, X: make([][][]complex64, len(rx))}
	for u := range rx {
		H := make([][]complex128, o)
		for l := range H {
			if norm[l] == 0 {
				continue
			}
			Y := g.Demod(f3, rx[u], off, l, buf)
			H[l] = make([]complex128, g.NSC)
			for k := range Y {
				if used[l][k] {
					H[l][k] = Y[k] / X[l][k]
				}
			}
		}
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
		gb := make([]complex128, nr)
		for l := range H {
			if H[l] == nil {
				continue
			}
			clear(gb)
			if scale {
				for k := a0; k <= b0; k++ {
					gb[k-a0] = H[l][k] * complex(w[k], 0)
				}
			} else {
				for k := range H[l] {
					gb[k] = H[l][k] * complex(w[k], 0)
				}
			}
			f.Inverse(gb)
			for n := 0; n < nmax; n++ {
				cube.X[u][n][l] = complex64(gb[n] * complex(norm[l], 0))
			}
		}
	}
	fillGaps(cube, norm)
	return cube, cd
}

// TestLabCompare scores the variants on every recorded CPI of the
// directories in SENF_LAB_DIRS (colon separated).
func TestLabCompare(t *testing.T) {
	dirs := os.Getenv("SENF_LAB_DIRS")
	if dirs == "" {
		t.Skip("SENF_LAB_DIRS not set")
	}
	c := MonoBaseline()
	c.NH, c.NV = 2, 2
	trp := TRP{Orient: geo.Orientation{Bearing: 0}}
	type score struct {
		cpis, drones, hits, fa, near int
		rerr, verr                   []float64
	}
	variants := []struct {
		name      string
		sfn, band bool
		scale     bool
		clean     bool
	}{{"production SenseMono (CLEAN), FindOffset", false, false, false, false}, {"production SenseMono (CLEAN), SFN timing", true, false, false, false}}
	for _, dir := range filepath.SplitList(dirs) {
		fs, first, ws, truth := labLoad(t, dir)
		g := GridMu(fs, 1, 51)
		sfn0 := labSFN0(t, dir)
		hs := int64(g.HalfSubframe())
		res := make([]score, len(variants))
		for _, w := range ws {
			tx, rx := labChannels(t, dir, w)
			for vi, v := range variants {
				off := g.FindOffset(tx)
				if v.sfn {
					off = int(((sfn0-int64(w.From))%hs + hs) % hs)
				}
				var dets []Detection
				if v.clean {
					cube, used, norm := labCube(c, g, tx, rx, off)
					dets = labClean(c, trp, cube, used, norm, 8)
				} else if v.band {
					cube, cd := labCubeVariant2(c, g, tx, rx, off, v.band, v.scale)
					dets = cd.Detect(trp, cube)
				} else {
					var err error
					if dets, err = c.SenseMono(g, tx, rx, off, 0, trp); err != nil {
						t.Fatal(err)
					}
				}
				centre := float64(w.From+uint64(off+g.SymbolStart(c.Occasions/2))-first) / fs
				i := sort.Search(len(truth), func(i int) bool { return truth[i].T > centre }) - 1
				tr := truth[max(i, 0)]
				r := &res[vi]
				r.cpis++
				r.drones += len(tr.Range)
				hit := make([]bool, len(tr.Range))
				for _, d := range dets {
					ok := false
					for j := range tr.Range {
						if math.Abs(d.Range-tr.Range[j]) < 6 && math.Abs(d.Vr-tr.Vr[j]) < 1 {
							if !hit[j] {
								r.rerr = append(r.rerr, math.Abs(d.Range-tr.Range[j]))
								r.verr = append(r.verr, math.Abs(d.Vr-tr.Vr[j]))
							}
							hit[j], ok = true, true
						}
					}
					if !ok {
						r.fa++
						near := false
						for j := range tr.Range {
							if math.Abs(d.Range-tr.Range[j]) < 6 && math.Abs(d.Vr-tr.Vr[j]) < 3.3 {
								near = true
							}
						}
						if near {
							r.near++
						}
					}
				}
				for _, h := range hit {
					if h {
						r.hits++
					}
				}
			}
		}
		for vi, v := range variants {
			r := res[vi]
			sort.Float64s(r.rerr)
			sort.Float64s(r.verr)
			med := func(x []float64) float64 {
				if len(x) == 0 {
					return math.NaN()
				}
				return x[len(x)/2]
			}
			t.Logf("%s | %-42s: drones detected %3d of %3d (%5.1f %%), false %4d (%4.1f per CPI; %d of them a drone with its speed 1 to 3.3 m/s off), range err p50 %.2f m, vr err p50 %.2f m/s",
				filepath.Base(filepath.Dir(dir)), v.name, r.hits, r.drones, 100*float64(r.hits)/float64(r.drones), r.fa, float64(r.fa)/float64(r.cpis), r.near, med(r.rerr), med(r.verr))
		}
	}
}

// TestLabBandDiag: per CPI, the band the band variant picks and its
// detections against the truth.
func TestLabBandDiag(t *testing.T) {
	dir := os.Getenv("SENF_LAB")
	if dir == "" {
		t.Skip("SENF_LAB not set")
	}
	c := MonoBaseline()
	c.NH, c.NV = 2, 2
	trp := TRP{Orient: geo.Orientation{Bearing: 0}}
	fs, first, ws, truth := labLoad(t, dir)
	g := GridMu(fs, 1, 51)
	sfn0 := labSFN0(t, dir)
	hs := int64(g.HalfSubframe())
	for wi, w := range ws {
		if wi%6 != 0 {
			continue
		}
		tx, rx := labChannels(t, dir, w)
		off := int(((sfn0-int64(w.From))%hs + hs) % hs)
		o := c.Occasions
		f3 := NewFFT3(g.N)
		buf := make([]complex128, g.N)
		mean := 0.0
		X := make([][]complex128, o)
		for l := range X {
			X[l] = g.Demod(f3, tx, off, l, buf)
			for _, v := range X[l] {
				mean += real(v)*real(v) + imag(v)*imag(v)
			}
		}
		mean /= float64(o * g.NSC)
		used := make([][]bool, o)
		for l := range X {
			used[l] = make([]bool, g.NSC)
			for k, v := range X[l] {
				used[l][k] = real(v)*real(v)+imag(v)*imag(v) > 1e-4*mean
			}
		}
		selectREs(used, g.NSC)
		a, b := labBand(used, g.NSC)
		kept := 0
		for _, u := range used {
			for _, v := range u {
				if v {
					kept++
					break
				}
			}
		}
		cube, cd := labCubeVariant2(c, g, tx, rx, off, true, false)
		dets := cd.Detect(trp, cube)
		centre := float64(w.From+uint64(off+g.SymbolStart(o/2))-first) / fs
		i := sort.Search(len(truth), func(i int) bool { return truth[i].T > centre }) - 1
		tr := truth[max(i, 0)]
		var ds []string
		for _, d := range dets {
			ds = append(ds, fmtf("r%.1f v%.2f snr%.0f", d.Range, d.Vr, 10*math.Log10(d.SNR)))
		}
		t.Logf("CPI %d band %d-%d (%d sc), %d symbols with REs; truth r %v vr %v; dets %v", wi, a, b, b-a+1, kept, tr.Range, tr.Vr, ds)
	}
}

// labUnit is the complex range-Doppler map (fftshifted Doppler, as
// Doppler leaves it) of a unit target at fractional range bin nR and
// Doppler bin dD (0 = zero Doppler), through exactly the steps of
// SenseMono and Detect: the same REs, static removal, window, per symbol
// normalization, gap filling and Doppler processing.
func labUnit(c Config, used [][]bool, norm []float64, nR, dD float64) [][]complex64 {
	o := c.Occasions
	nsc := c.NSC
	nr, nmax := c.RangeBins()
	w := Hann(nsc)
	H := make([][]complex128, o)
	for l := range H {
		if norm[l] == 0 {
			continue
		}
		H[l] = make([]complex128, nsc)
		pl := cmplx.Exp(complex(0, 2*math.Pi*float64(l)*dD/float64(o)))
		for k := range H[l] {
			if used[l][k] {
				H[l][k] = cmplx.Exp(complex(0, -2*math.Pi*float64(k)*nR/float64(nr))) * pl
			}
		}
	}
	for k := 0; k < nsc; k++ {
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
	cube := &Cube{U: 1, NBins: nmax, O: o, X: [][][]complex64{make([][]complex64, nmax)}}
	for n := range cube.X[0] {
		cube.X[0][n] = make([]complex64, o)
	}
	f := NewFFT(nr)
	gb := make([]complex128, nr)
	for l := range H {
		if H[l] == nil {
			continue
		}
		clear(gb)
		for k := range H[l] {
			gb[k] = H[l][k] * complex(w[k], 0)
		}
		f.Inverse(gb)
		for n := 0; n < nmax; n++ {
			cube.X[0][n][l] = complex64(gb[n] * complex(norm[l], 0))
		}
	}
	fillGaps(cube, norm)
	c.Doppler(cube)
	return cube.X[0]
}

// labFit is the least squares amplitude per element of the unit map P in
// the measured maps X, over the cells within (dn, dd) of (n, d), and the
// energy it explains.
func labFit(X [][][]complex64, P [][]complex64, n, d, dn, dd int) ([]complex128, float64) {
	o := len(P[0])
	a := make([]complex128, len(X))
	var e float64
	for u := range X {
		var num complex128
		var den float64
		for i := max(0, n-dn); i <= min(len(P)-1, n+dn); i++ {
			for j := d - dd; j <= d+dd; j++ {
				jj := (j%o + o) % o
				p := complex128(P[i][jj])
				num += cmplx.Conj(p) * complex128(X[u][i][jj])
				den += real(p)*real(p) + imag(p)*imag(p)
			}
		}
		if den > 0 {
			a[u] = num / complex(den, 0)
			e += real(num*cmplx.Conj(num)) / den
		}
	}
	return a, e
}

// labClean: Detect with successive cancellation. The strongest CFAR cell
// is explained by the hypothesis, among a target there or a target whose
// TDD copy lies there (k = +-1, +-2 periods), whose unit response through
// the pipeline explains the most energy; that target's full response
// (range sidelobes, Doppler and TDD copies) is subtracted from every
// element's map with its least squares amplitudes, and the next strongest
// cell is taken, until CFAR finds none or maxTargets.
func labClean(c Config, t TRP, cube *Cube, used [][]bool, norm []float64, maxTargets int) []Detection {
	p := c.Doppler(cube)
	o := cube.O
	nr, _ := c.RangeBins()
	binR := geo.SpeedOfLight / (2 * float64(nr) * c.SCS())
	lam := c.Lambda()
	step := float64(o) * c.SlowTime / c.TDDPeriod
	var out []Detection
	// model[n][d]: the power the extracted targets' responses put in each
	// cell; a candidate under kappa times it is a residual of their
	// cancellation, not a target (the cancellation leaves at most -7 dB of
	// the model in a cell, measured on the Sionna bench)
	const kappa = 0.25
	model := make([][]float64, len(p))
	for i := range model {
		model[i] = make([]float64, len(p[i]))
	}
	for it := 0; it < maxTargets; it++ {
		cells := c.CFAR(p, cube.U)
		var best cell
		found := false
		for _, k := range cells {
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
		if v/best.noise-1 <= 0 {
			break
		}
		nR := float64(n) + interp(p[n-1][d], v, p[n+1][d])
		dD := float64(d-o/2) + interp(p[n][(d+o-1)%o], v, p[n][(d+1)%o])
		// hypotheses: a target at dD, or one whose TDD copy is at dD
		hyps := []float64{dD}
		if c.TDDPeriod > 0 {
			for _, k := range []float64{-2, -1, 1, 2} {
				if h := dD + k*step; math.Abs(h) < float64(o/2) {
					hyps = append(hyps, h)
				}
			}
		}
		var bestP [][]complex64
		var bestA []complex128
		bestE, bestH := -1.0, dD
		// maximum likelihood among the hypotheses: the least squares fit of
		// each hypothesis' full response over the whole map (the same cells
		// for every hypothesis), amplitudes per element
		for _, h := range hyps {
			P := labUnit(c, used, norm, nR, h)
			a, e := labFit(cube.X, P, n, d, len(P), o/2)
			if e > bestE {
				bestE, bestH, bestP, bestA = e, h, P, a
			}
		}
		det := Detection{RangeBin: nR, DopplerBin: bestH, SNR: v/best.noise - 1, power: v}
		det.Range = nR * binR
		det.Vr = geo.Wrap(-lam*bestH/(2*float64(o)*c.Trs()), c.Period())
		det.PhiLCS, det.ThetaLCS = c.Angles(bestA)
		det.Az, det.Zen, _ = geo.Angles(t.Orient.LCSToENU(det.PhiLCS, det.ThetaLCS))
		out = append(out, det)
		for u := range cube.X {
			for i := range cube.X[u] {
				for j := range cube.X[u][i] {
					m := bestA[u] * complex128(bestP[i][j])
					cube.X[u][i][j] -= complex64(m)
					model[i][j] += real(m)*real(m) + imag(m)*imag(m)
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

// TestLabUnitMatch: how well the unit response explains the strongest
// target of one CPI: the range and Doppler cuts through it before and after
// subtracting its fitted unit response.
func TestLabUnitMatch(t *testing.T) {
	dir := os.Getenv("SENF_LAB")
	if dir == "" {
		t.Skip("SENF_LAB not set")
	}
	c := MonoBaseline()
	c.NH, c.NV = 2, 2
	fs, _, ws, _ := labLoad(t, dir)
	g := GridMu(fs, 1, 51)
	var ci int
	fmt.Sscan(os.Getenv("SENF_LAB_CPI"), &ci)
	tx, rx := labChannels(t, dir, ws[ci])
	hs := int64(g.HalfSubframe())
	off := int(((labSFN0(t, dir)-int64(ws[ci].From))%hs + hs) % hs)
	cube, used, norm := labCube(c, g, tx, rx, off)
	p := c.Doppler(cube)
	o := cube.O
	bn, bd, bv := 0, 0, 0.0
	for n := 3; n < len(p)-1; n++ {
		for d := range p[n] {
			if abs(d-o/2) <= 2 {
				continue
			}
			if p[n][d] > bv {
				bn, bd, bv = n, d, p[n][d]
			}
		}
	}
	nR := float64(bn) + interp(p[bn-1][bd], bv, p[bn+1][bd])
	dD := float64(bd-o/2) + interp(p[bn][bd-1], bv, p[bn][bd+1])
	P := labUnit(c, used, norm, nR, dD)
	a, _ := labFit(cube.X, P, bn, bd, 2, 2)
	if os.Getenv("SENF_LAB_REFINE") != "" {
		// refine the fractional position: the offsets that explain the most
		// energy over the sidelobe region (+-24 range, +-16 Doppler bins)
		bestE := -1.0
		r0, d0 := nR, dD
		for _, sr := range []float64{0.2, 0.05, 0.0125} {
			cr, cdd := r0, d0
			for _, er := range []float64{-sr, 0, sr} {
				for _, ed := range []float64{-sr, 0, sr} {
					Q := labUnit(c, used, norm, cr+er, cdd+ed)
					_, e := labFit(cube.X, Q, bn, bd, 24, 16)
					if e > bestE {
						bestE, r0, d0 = e, cr+er, cdd+ed
					}
				}
			}
		}
		t.Logf("refined: range bin %.3f -> %.3f, Doppler bin %.3f -> %.3f", nR, r0, dD, d0)
		nR, dD = r0, d0
		P = labUnit(c, used, norm, nR, dD)
		a, _ = labFit(cube.X, P, bn, bd, 24, 16)
	}
	cut := func(tag string) {
		var r, dq []string
		for _, q := range []int{-16, -8, -4, 0, 4, 8, 16, 20, 39} {
			n := bn + q
			if n < 0 || n >= len(p) {
				continue
			}
			var s float64
			for u := range cube.X {
				x := cube.X[u][n][bd]
				s += float64(real(x)*real(x) + imag(x)*imag(x))
			}
			r = append(r, fmtf("%+d:%.1f", q, 10*math.Log10(s/bv+1e-30)))
		}
		for _, q := range []int{-15, -7, -1, 0, 1, 7, 15} {
			d := ((bd+q)%o + o) % o
			var s float64
			for u := range cube.X {
				x := cube.X[u][bn][d]
				s += float64(real(x)*real(x) + imag(x)*imag(x))
			}
			dq = append(dq, fmtf("%+d:%.1f", q, 10*math.Log10(s/bv+1e-30)))
		}
		t.Logf("%s: range cut (bins: dB re peak) %v; Doppler cut %v", tag, r, dq)
	}
	t.Logf("target at range bin %.2f, Doppler bin %.2f; amplitudes %v", nR, dD, a)
	// the model alone, scaled by the element 0 amplitude
	var mr []string
	pv := cmplx.Abs(complex128(P[bn][bd]))
	for _, q := range []int{-16, -8, -4, 0, 4, 8, 16, 20, 39} {
		if n := bn + q; n >= 0 && n < len(P) {
			mr = append(mr, fmtf("%+d:%.1f", q, 20*math.Log10(cmplx.Abs(complex128(P[n][bd]))/pv+1e-30)))
		}
	}
	t.Logf("model range cut: %v", mr)
	cut("measured before")
	for u := range cube.X {
		for i := range cube.X[u] {
			for j := range cube.X[u][i] {
				cube.X[u][i][j] -= complex64(a[u] * complex128(P[i][j]))
			}
		}
	}
	cut("after subtracting")
}

// TestLabCleanCPI prints what labClean extracts from one CPI.
func TestLabCleanCPI(t *testing.T) {
	dir := os.Getenv("SENF_LAB")
	if dir == "" {
		t.Skip("SENF_LAB not set")
	}
	c := MonoBaseline()
	c.NH, c.NV = 2, 2
	trp := TRP{Orient: geo.Orientation{Bearing: 0}}
	fs, first, ws, truth := labLoad(t, dir)
	g := GridMu(fs, 1, 51)
	var ci int
	fmt.Sscan(os.Getenv("SENF_LAB_CPI"), &ci)
	tx, rx := labChannels(t, dir, ws[ci])
	hs := int64(g.HalfSubframe())
	off := int(((labSFN0(t, dir)-int64(ws[ci].From))%hs + hs) % hs)
	cube, used, norm := labCube(c, g, tx, rx, off)
	dets := labClean(c, trp, cube, used, norm, 8)
	centre := float64(ws[ci].From+uint64(off+g.SymbolStart(c.Occasions/2))-first) / fs
	i := sort.Search(len(truth), func(i int) bool { return truth[i].T > centre }) - 1
	tr := truth[max(i, 0)]
	t.Logf("truth r %v vr %v az %v zen %v", tr.Range, tr.Vr, tr.Az, tr.Zen)
	for k, d := range dets {
		t.Logf("  extracted %d: r %.1f vr %.2f az %.1f zen %.1f SNR %.1f dB", k, d.Range, d.Vr, d.Az/Deg, d.Zen/Deg, 10*math.Log10(d.SNR))
	}
}

// TestLabSensitivity: the production SenseMono (CLEAN, SFN timing) with the
// residual guard at 0.15, 0.25 and 0.35, each scored with a strict, the
// default and a loose matching tolerance, on the CPIs of SENF_LAB_DIRS.
func TestLabSensitivity(t *testing.T) {
	dirs := os.Getenv("SENF_LAB_DIRS")
	if dirs == "" {
		t.Skip("SENF_LAB_DIRS not set")
	}
	trp := TRP{Orient: geo.Orientation{Bearing: 0}}
	tols := []struct {
		name  string
		r, vr float64
	}{{"strict <3 m <0.5 m/s", 3, 0.5}, {"default <6 m <1 m/s", 6, 1}, {"loose <10 m <2.2 m/s", 10, 2.2}}
	for _, dir := range filepath.SplitList(dirs) {
		fs, first, ws, truth := labLoad(t, dir)
		g := GridMu(fs, 1, 51)
		sfn0 := labSFN0(t, dir)
		hs := int64(g.HalfSubframe())
		for _, kappa := range []float64{0.15, 0.25, 0.35} {
			c := MonoBaseline()
			c.NH, c.NV = 2, 2
			c.CleanKappa = kappa
			hits := make([]int, len(tols))
			fa := make([]int, len(tols))
			drones, cpis := 0, 0
			for _, w := range ws {
				tx, rx := labChannels(t, dir, w)
				off := int(((sfn0-int64(w.From))%hs + hs) % hs)
				dets, err := c.SenseMono(g, tx, rx, off, 0, trp)
				if err != nil {
					t.Fatal(err)
				}
				centre := float64(w.From+uint64(off+g.SymbolStart(c.Occasions/2))-first) / fs
				i := sort.Search(len(truth), func(i int) bool { return truth[i].T > centre }) - 1
				tr := truth[max(i, 0)]
				cpis++
				drones += len(tr.Range)
				for ti, tol := range tols {
					hit := make([]bool, len(tr.Range))
					for _, d := range dets {
						ok := false
						for j := range tr.Range {
							if math.Abs(d.Range-tr.Range[j]) < tol.r && math.Abs(d.Vr-tr.Vr[j]) < tol.vr {
								hit[j], ok = true, true
							}
						}
						if !ok {
							fa[ti]++
						}
					}
					for _, h := range hit {
						if h {
							hits[ti]++
						}
					}
				}
			}
			for ti, tol := range tols {
				t.Logf("%s | kappa %.2f | %-22s: detected %5.1f %%, false %.2f per CPI",
					filepath.Base(filepath.Dir(dir)), kappa, tol.name, 100*float64(hits[ti])/float64(drones), float64(fa[ti])/float64(cpis))
			}
		}
	}
}

// TestLabAngleErrors: on the CPIs of SENF_LAB, the detections matched to a
// drone (range and radial velocity) with an angle error over 10 degrees, and
// whether another drone shares their range-Doppler cell (within 1.5 range
// and 1.5 Doppler bins), which a single detection cannot resolve.
func TestLabAngleErrors(t *testing.T) {
	dir := os.Getenv("SENF_LAB")
	if dir == "" {
		t.Skip("SENF_LAB not set")
	}
	c := MonoBaseline()
	c.NH, c.NV = 2, 2
	trp := TRP{Orient: geo.Orientation{Bearing: 0}}
	fs, first, ws, truth := labLoad(t, dir)
	g := GridMu(fs, 1, 51)
	sfn0 := labSFN0(t, dir)
	hs := int64(g.HalfSubframe())
	nr, _ := c.RangeBins()
	binR := geo.SpeedOfLight / (2 * float64(nr) * c.SCS())
	binV := c.Lambda() / (2 * float64(c.Occasions) * c.Trs())
	var matched, big, bigShared, pairs, cpis int
	for _, w := range ws {
		tx, rx := labChannels(t, dir, w)
		off := int(((sfn0-int64(w.From))%hs + hs) % hs)
		dets, err := c.SenseMono(g, tx, rx, off, 0, trp)
		if err != nil {
			t.Fatal(err)
		}
		centre := float64(w.From+uint64(off+g.SymbolStart(c.Occasions/2))-first) / fs
		i := sort.Search(len(truth), func(i int) bool { return truth[i].T > centre }) - 1
		tr := truth[max(i, 0)]
		cpis++
		shared := func(j int) bool {
			for q := range tr.Range {
				if q != j && math.Abs(tr.Range[q]-tr.Range[j]) < 1.5*binR && math.Abs(tr.Vr[q]-tr.Vr[j]) < 1.5*binV {
					return true
				}
			}
			return false
		}
		for j := range tr.Range {
			if shared(j) {
				pairs++
			}
		}
		for _, d := range dets {
			for j := range tr.Range {
				if math.Abs(d.Range-tr.Range[j]) < 6 && math.Abs(d.Vr-tr.Vr[j]) < 1 {
					matched++
					da := math.Abs(geo.Wrap(d.Az-tr.Az[j]*Deg, 2*math.Pi)) / Deg
					dz := math.Abs(d.Zen/Deg - tr.Zen[j])
					if math.Max(da, dz) > 10 {
						big++
						if shared(j) {
							bigShared++
						}
					}
					break
				}
			}
		}
	}
	t.Logf("%d CPIs: %d drone-CPIs share a range-Doppler cell with another drone; %d matched detections, %d with an angle error > 10 deg, %d of those in a shared cell",
		cpis, pairs, matched, big, bigShared)
}
