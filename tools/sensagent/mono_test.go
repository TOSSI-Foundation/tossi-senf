// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"math"
	"math/cmplx"
	"math/rand/v2"
	"testing"

	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/radar"
)

const (
	tFS = 23.04e6
	tFC = 3.75e9
)

// testMono is a channel with the given drones, amplitude 1 per drone at
// 1 m (amp0 = 1, so a = 1/R^2), no leakage and no noise unless set, fed
// with n samples of complex white noise of unit power.
func testMono(drones []orbit, n int) (*mono, []complex64) {
	m := &mono{fs: tFS, fc: tFC, g: radar.Grid{FS: tFS}, drones: drones, rng: rand.New(rand.NewPCG(1, 2))}
	m.setArray(1, 1, 0)
	for range drones {
		m.amp0 = append(m.amp0, 1)
	}
	rng := rand.New(rand.NewPCG(3, 4))
	x := make([]complex64, n)
	for i := range x {
		x[i] = complex(float32(rng.NormFloat64()/math.Sqrt2), float32(rng.NormFloat64()/math.Sqrt2))
	}
	m.push(x)
	return m, x
}

// A static drone at a range of a whole number of samples: the receive
// samples are the transmitted ones delayed by that number, times 1/R^2 and
// the carrier phase exp(-j 2 pi fc 2R/c), exactly (the fractional delay
// filter is a single tap at an integer delay).
func TestMonoStaticEcho(t *testing.T) {
	d := 40 // samples: R = 260.2 m
	r := float64(d) * geo.SpeedOfLight / (2 * tFS)
	m, x := testMono([]orbit{{cx: 0, cy: r, r: 0, h: 0, w: 0}}, 20000)
	y := m.receive(5000, 4000)[0]
	ph := cmplx.Exp(complex(0, -2*math.Pi*math.Mod(tFC*2*r/geo.SpeedOfLight, 1)))
	var worst float64
	for k := range y {
		want := complex128(x[5000+k-d]) * ph / complex(r*r, 0)
		worst = max(worst, cmplx.Abs(complex128(y[k])-want)/cmplx.Abs(want))
	}
	if worst > 1e-4 {
		t.Fatalf("static echo: worst relative error %.2e", worst)
	}
}

// A drone flying radially away at v: the phase of y[k] conj(x[k-d]) turns
// at the Doppler frequency -2 v fc / c.
func TestMonoDoppler(t *testing.T) {
	v := 20.0
	r0 := 300.0
	// a circle of huge radius through (0, r0) at phase pi, centre (big, r0):
	// there the velocity is (0, -big w), radial along +y for w = -v/big; the
	// path bends (v t)^2 / (2 big), nothing in the test's 4 ms
	big := 1e9
	o := orbit{cx: big, cy: r0, r: big, w: -v / big, ph: math.Pi}
	m, x := testMono([]orbit{o}, 100000)
	from, n := int64(2000), 92160
	y := m.receive(from, n)[0]
	// correlate in 0.25 ms blocks at the (rounded) delay (500 Hz turns an
	// eighth of a cycle per block, no ambiguity), then the mean phase step
	var prev complex128
	var turn, w float64
	const blk = 5760
	for b := 0; b+blk <= n; b += blk {
		tm := (float64(from) + float64(b) + blk/2) / tFS
		d := int(math.Round(2 * o.pos(tm).Norm() / geo.SpeedOfLight * tFS))
		var c complex128
		for k := b; k < b+blk; k++ {
			c += complex128(y[k]) * cmplx.Conj(complex128(x[int(from)+k-d]))
		}
		if b > 0 {
			turn += cmplx.Phase(c * cmplx.Conj(prev))
			w++
		}
		prev = c
	}
	fd := turn / w / (2 * math.Pi * blk / tFS)
	want := -2 * v * tFC / geo.SpeedOfLight
	if math.Abs(fd-want) > 0.01*math.Abs(want) {
		t.Fatalf("Doppler %.1f Hz, want %.1f Hz", fd, want)
	}
}

// Answering in pieces gives the same samples as one answer (the gNB asks
// for receive buffers of its own size).
func TestMonoChunks(t *testing.T) {
	o := orbit{cx: 100, cy: 400, r: 120, h: 80, w: 0.15, ph: 1}
	m, _ := testMono([]orbit{o}, 60000)
	all := m.receive(1000, 50000)[0]
	var got []complex64
	for from := 1000; from < 51000; from += 7000 {
		got = append(got, m.receive(int64(from), min(7000, 51000-from))[0]...)
	}
	for k := range all {
		if cmplx.Abs(complex128(all[k]-got[k])) > 1e-6*cmplx.Abs(complex128(all[k]))+1e-12 {
			t.Fatalf("sample %d: %v in one, %v in pieces", k, all[k], got[k])
		}
	}
}

// Leakage is the transmitted signal at -iso dB; the noise power is
// noise x the reference transmit power.
func TestMonoLeakNoise(t *testing.T) {
	m, x := testMono(nil, 200000)
	m.leak = math.Pow(10, -65.0/20)
	y := m.receive(0, 100000)[0]
	for k := range 1000 {
		if cmplx.Abs(complex128(y[k]-x[k]*complex(float32(m.leak), 0))) > 1e-9 {
			t.Fatalf("leakage at %d", k)
		}
	}
	m.leak, m.noise = 0, 1e-3
	y = m.receive(0, 100000)[0]
	var p float64
	for _, v := range y {
		p += float64(real(v)*real(v) + imag(v)*imag(v))
	}
	p /= float64(len(y))
	if want := 1e-3 * m.pRef; math.Abs(p/want-1) > 0.03 {
		t.Fatalf("noise power %.3g, want %.3g", p, want)
	}
}

// The noise against the transmitted power follows kTB and the noise
// figure: 46 dBm, 23.04 MHz, NF 7 dB gives P/N = 46 - (-174 + 73.6 + 7)
// = 139.4 dB.
func TestMonoNoiseLevel(t *testing.T) {
	c := newCell(geo.Geodetic{Lat: 52.52, Lon: 13.4, H: 25}, 0, 1, 1, radar.TDBaseline())
	m := newMono(c, tFS, tFC, 65, 46, 7, 8, 1)
	if got := -10 * math.Log10(m.noise); math.Abs(got-139.38) > 0.01 {
		t.Fatalf("P/N %.2f dB", got)
	}
}

// The block-linear echo equals radar.Grid.Echo (exact orbit and phase per
// sample) times the amplitude, for a fast drone on a tight circle.
func TestMonoEchoMatchesReference(t *testing.T) {
	o := orbit{cx: 50, cy: 200, r: 30, h: 40, w: 25.0 / 30, ph: 0.3}
	m, x := testMono([]orbit{o}, 60000)
	b0, b1 := 1024, 1024+40*monoBlock
	got := m.echo(x, b0, b1, 0, o, 1)
	ref := m.g.Echo(x, b0, b1, 0, tFC, func(t float64) float64 { return o.pos(t).Norm() }, monoBlock)
	var worst float64
	for k := range got {
		b := b0 + k/monoBlock*monoBlock
		rm := o.pos((float64(b) + monoBlock/2) / tFS).Norm()
		want := complex128(ref[k]) / complex(rm*rm, 0)
		worst = max(worst, cmplx.Abs(complex128(got[k])-want)/cmplx.Abs(want))
	}
	if worst > 1e-3 {
		t.Fatalf("worst relative error against radar.Grid.Echo %.2e", worst)
	}
	t.Logf("worst relative error against radar.Grid.Echo %.2e", worst)
}

// One 30 kHz slot (0.5 ms at 23.04 Msps) of receive samples, three drones.
func BenchmarkMonoSlot(b *testing.B) {
	os := []orbit{{cx: 100, cy: 400, r: 120, h: 80, w: 0.15, ph: 1}, {cx: -50, cy: 300, r: 90, h: 60, w: -0.2}, {cx: 0, cy: 450, r: 150, h: 120, w: 0.1, ph: 2}}
	m, _ := testMono(os, 100000)
	m.noise = 1e-14
	b.ResetTimer()
	for range b.N {
		m.receive(20000, 11520)
	}
}
