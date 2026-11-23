// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"math/cmplx"
	"math/rand/v2"
	"sync"

	"github.com/Shiva-Marshall/tossi-senf/internal/geo"
	"github.com/Shiva-Marshall/tossi-senf/internal/radar"
)

// mono is the monostatic channel of a sensing gNB for the standalone mode
// (docs/monostatic-gnb-plan.md, phase 1): what the gNB's own receive port
// hears while it transmits. Receive sample k is
//
//	y[k] = sum_d a_d x(k - tau_d(t) fs) exp(-j 2 pi fc tau_d(t))
//	     + 10^(-iso/20) x[k] + n[k]
//
// with x the gNB's transmitted samples (the ZMQ downlink, whose stream
// position is the radio timestamp), tau_d = 2 R_d(t) / c for each drone,
// a_d^2 = G^2 lambda^2 sigma_d / ((4 pi)^3 R_d^4) (radar equation, x in
// units of the transmitted amplitude), the direct transmit to receive
// leakage at isolation iso dB (TR 38.765 Annex A: 65 or 80 dB, separate
// arrays), and complex white noise of power P_tx / (P_tx,dBm - N_dBm) with
// N = -174 dBm/Hz + 10 log10(fs) + NF. One receive port, no array yet.
type mono struct {
	fs, fc float64
	g      radar.Grid
	drones []orbit
	amp0   []float64 // G lambda sqrt(sigma) / (4 pi)^1.5 per drone: amplitude = amp0 / R^2
	leak   float64
	noise  float64 // noise power relative to the transmitted power
	rng    *rand.Rand

	mu   sync.Mutex
	hist []complex64 // transmitted samples [base, base+len(hist))
	base int64
	pRef float64 // power of the transmitted samples in a fully used symbol

	truth     *json.Encoder
	nextTruth float64
	capW      io.Writer
	capFrom   int64
	capLeft   int
}

// monoKeep is how many transmitted samples are held (45 ms at 23.04 Msps;
// the receive side runs a few milliseconds behind).
const monoKeep = 1 << 20

// monoBlock is the block of radio time over which an echo's delay and
// amplitude are held (11 us: a drone moves under a millimetre).
const monoBlock = 256

// monoAhead is how many transmitted samples past the last receive sample
// an answer needs: the rest of its last block and the interpolation filter.
const monoAhead = monoBlock + 32

// newMono builds the channel for the cell's drones with one fixed radar
// cross section each (Swerling 0, drawn from the scenario's distribution).
func newMono(c *cell, fs, fc, isoDB, txDBm, nfDB, gainDBi float64, seed uint64) *mono {
	rng := rand.New(rand.NewPCG(seed, 11))
	m := &mono{fs: fs, fc: fc, g: radar.Grid{FS: fs}, drones: c.drones, rng: rng,
		leak:  math.Pow(10, -isoDB/20),
		noise: math.Pow(10, (-174+10*math.Log10(fs)+nfDB-txDBm)/10)}
	lambda := geo.SpeedOfLight / fc
	g := math.Pow(10, gainDBi/10)
	for range c.drones {
		sigma := radar.DrawRCS(rng, c.sc.Radio.RCSMeanDBsm, c.sc.Radio.RCSSpreadDB)
		m.amp0 = append(m.amp0, g*lambda*math.Sqrt(sigma)/math.Pow(4*math.Pi, 1.5))
	}
	return m
}

// push appends transmitted samples (radio time = stream position).
func (m *mono) push(x []complex64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// the reference transmit power: the strongest mean power of a message
	// (the scheduler leaves parts of the grid empty, so the mean of a
	// message is at most the full grid's)
	var p float64
	for _, v := range x {
		p += float64(real(v)*real(v) + imag(v)*imag(v))
	}
	if len(x) > 0 {
		m.pRef = max(m.pRef, p/float64(len(x)))
	}
	m.hist = append(m.hist, x...)
	if over := len(m.hist) - monoKeep; over > monoKeep/4 {
		m.hist = append(m.hist[:0:0], m.hist[over:]...)
		m.base += int64(over)
	}
}

// receive returns the receive samples [from, from+n). The transmitted
// samples must be held to from+n+fracTaps/2.
func (m *mono) receive(from int64, n int) []complex64 {
	// the echoes are computed on blocks of monoBlock samples of radio time
	// (delay and amplitude held per block, phase exact per sample), so the
	// answer does not depend on how the gNB splits its requests
	a0 := from / monoBlock * monoBlock
	a1 := (from + int64(n) + monoBlock - 1) / monoBlock * monoBlock
	// copy the window the echoes need: up to 1.2 km of delay before a0
	back := int(2*1200/geo.SpeedOfLight*m.fs) + 32
	m.mu.Lock()
	lo := max(a0-int64(back), m.base)
	hi := min(a1+32, m.base+int64(len(m.hist)))
	x := append([]complex64(nil), m.hist[lo-m.base:hi-m.base]...)
	pRef := m.pRef
	m.mu.Unlock()

	y := make([]complex64, n)
	off := int(from - lo)
	t0 := float64(lo) / m.fs
	parts := make([][]complex64, len(m.drones))
	var wg sync.WaitGroup
	for i, o := range m.drones {
		wg.Add(1)
		go func() {
			defer wg.Done()
			parts[i] = m.echo(x, int(a0-lo), int(a1-lo), t0, o, m.amp0[i])
		}()
	}
	wg.Wait()
	for _, e := range parts {
		for k := range y {
			y[k] += e[int(from-a0)+k]
		}
	}
	l := float32(m.leak)
	s := math.Sqrt(m.noise * pRef / 2)
	for k := range y {
		y[k] += x[off+k]*complex(l, 0) + complex(float32(s*m.rng.NormFloat64()), float32(s*m.rng.NormFloat64()))
	}
	m.writeTruth(from, n)
	m.capture(from, y)
	return y
}

// echo returns one drone's echo, amplitude included, for the samples
// [b0, b1) of x (x[0] at radio time t0), b0 and b1 on block boundaries.
// Per block of monoBlock samples the delay and amplitude are held at the
// block's centre (as radar.Grid.Echo), and the carrier phase
// -2 pi fc 2 R(t) / c follows R linearly from the block's start to its end
// by a fixed rotation per sample (the range is linear to well under a
// millimetre over 11 us).
func (m *mono) echo(x []complex64, b0, b1 int, t0 float64, o orbit, amp0 float64) []complex64 {
	out := make([]complex64, b1-b0)
	c := geo.SpeedOfLight
	for b := b0; b < b1; b += monoBlock {
		ts, te := t0+float64(b)/m.fs, t0+float64(b+monoBlock)/m.fs
		rs, re, rm := o.pos(ts).Norm(), o.pos(te).Norm(), o.pos((ts+te)/2).Norm()
		d := 2 * rm / c * m.fs
		taps := fracFilter(math.Ceil(d) - d)
		p := cmplx.Rect(amp0/(rm*rm), -2*math.Pi*math.Mod(m.fc*2*rs/c, 1))
		rot := cmplx.Rect(1, -2*math.Pi*m.fc*2*(re-rs)/c/monoBlock)
		i0 := b - int(math.Ceil(d)) - fracTaps/2 + 1
		for n := b; n < b+monoBlock; n++ {
			var acc complex128
			for t, w := range taps {
				if i := i0 + (n - b) + t; i >= 0 && i < len(x) {
					acc += complex128(x[i]) * complex(w, 0)
				}
			}
			out[n-b0] = complex64(acc * p)
			p *= rot
		}
	}
	return out
}

// fracTaps and fracFilter: the Blackman windowed sinc fractional delay
// filter of radar.Grid.Echo; the taps for the fractional part mu put the
// interpolation point mu after tap fracTaps/2 - 1.
const fracTaps = 32

func fracFilter(mu float64) []float64 {
	taps := make([]float64, fracTaps)
	for t := range taps {
		u := float64(t-fracTaps/2+1) - mu
		sinc := 1.0
		if u != 0 {
			sinc = math.Sin(math.Pi*u) / (math.Pi * u)
		}
		w := 0.42 + 0.5*math.Cos(2*math.Pi*u/fracTaps) + 0.08*math.Cos(4*math.Pi*u/fracTaps)
		taps[t] = sinc * w
	}
	return taps
}

// writeTruth logs the drones' range and radial velocity every 0.1 s of
// radio time, as JSON lines {"t":..,"range":[..],"vr":[..]}.
func (m *mono) writeTruth(from int64, n int) {
	if m.truth == nil {
		return
	}
	end := float64(from+int64(n)) / m.fs
	for ; m.nextTruth < end; m.nextTruth += 0.1 {
		t := m.nextTruth
		var rs, vs []float64
		for _, o := range m.drones {
			p, v := o.pos(t), o.vel(t)
			rs = append(rs, math.Round(p.Norm()*1000)/1000)
			vs = append(vs, math.Round(p.Dot(v)/p.Norm()*1000)/1000)
		}
		_ = m.truth.Encode(map[string]any{"t": math.Round(t*1e6) / 1e6, "range": rs, "vr": vs})
	}
}

// capture writes the receive samples from radio sample capFrom on, capLeft
// of them, as complex float32.
func (m *mono) capture(from int64, y []complex64) {
	if m.capW == nil || m.capLeft <= 0 || from+int64(len(y)) <= m.capFrom {
		return
	}
	if from < m.capFrom {
		y = y[m.capFrom-from:]
	}
	y = y[:min(len(y), m.capLeft)]
	b := make([]byte, 8*len(y))
	for i, v := range y {
		binary.LittleEndian.PutUint32(b[8*i:], math.Float32bits(real(v)))
		binary.LittleEndian.PutUint32(b[8*i+4:], math.Float32bits(imag(v)))
	}
	_, _ = m.capW.Write(b)
	m.capLeft -= len(y)
}
