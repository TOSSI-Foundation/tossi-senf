// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package monosense

import (
	"context"
	"encoding/binary"
	"log/slog"
	"math"
	"math/rand/v2"
	"os"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/TOSSI-Foundation/tossi-senf/internal/ns"
	"github.com/TOSSI-Foundation/tossi-senf/internal/nsap"
	"github.com/TOSSI-Foundation/tossi-senf/internal/radar"
)

// ofdm is nsym CP-OFDM symbols of random QPSK on the grid's used
// subcarriers, from a half subframe boundary on, at rms amplitude 0.1.
func ofdm(g radar.Grid, nsym int, rng *rand.Rand) []complex64 {
	f := radar.NewFFT3(g.N)
	buf := make([]complex128, g.N)
	var x []complex64
	scale := 0.1 / math.Sqrt(float64(g.NSC)) // the inverse FFT is not normalised
	hs := g.HalfSubframe()
	for l := 0; l < nsym; l++ {
		clear(buf)
		for k := 0; k < g.NSC; k++ {
			buf[((k-g.NSC/2)%g.N+g.N)%g.N] = complex(float64(2*rng.IntN(2)-1), float64(2*rng.IntN(2)-1)) / math.Sqrt2
		}
		f.Inverse(buf)
		// the symbol's length with its cyclic prefix, from the grid's symbol starts
		in := len(x) % hs
		i := 0
		for g.SymbolStart(i+1) <= in {
			i++
		}
		cp := g.SymbolStart(i+1) - g.SymbolStart(i) - g.N
		for j := g.N - cp; j < g.N; j++ {
			x = append(x, complex64(buf[j]*complex(scale, 0)))
		}
		for j := 0; j < g.N; j++ {
			x = append(x, complex64(buf[j]*complex(scale, 0)))
		}
	}
	return x
}

// ring is a tap in memory in the gNB's layout, written by the test.
type ring struct {
	mem       []byte
	size, pos uint64
	seq       uint64
}

func newRing(size uint64) *ring {
	mem := make([]byte, 4096+size)
	copy(mem, "OCSTAP01")
	binary.LittleEndian.PutUint32(mem[8:], 1)
	binary.LittleEndian.PutUint32(mem[12:], 4096)
	binary.LittleEndian.PutUint64(mem[16:], size)
	return &ring{mem: mem, size: size}
}

func (r *ring) write(typ uint32, ts uint64, ch ...[]complex64) {
	ns := len(ch[0])
	data := uint64(len(ch) * ns * 4)
	n := 32 + (data+7)&^7
	off := r.pos % r.size
	if off+n > r.size {
		binary.LittleEndian.PutUint32(r.mem[4096+off:], 0x53454e53)
		binary.LittleEndian.PutUint32(r.mem[4096+off+4:], 0)
		r.pos += r.size - off
		off = 0
	}
	h := r.mem[4096+off:]
	binary.LittleEndian.PutUint32(h, 0x53454e53)
	binary.LittleEndian.PutUint32(h[4:], typ)
	binary.LittleEndian.PutUint64(h[8:], ts)
	binary.LittleEndian.PutUint32(h[16:], uint32(ns))
	binary.LittleEndian.PutUint32(h[20:], uint32(len(ch)))
	binary.LittleEndian.PutUint64(h[24:], r.seq)
	r.seq++
	p := h[32:]
	q := func(v float32) uint16 { return uint16(int16(math.Round(float64(max(-1, min(1, v)) * 32767)))) }
	for c, y := range ch {
		for i, v := range y {
			binary.LittleEndian.PutUint16(p[(c*ns+i)*4:], q(real(v)))
			binary.LittleEndian.PutUint16(p[(c*ns+i)*4+2:], q(imag(v)))
		}
	}
	r.pos += n
	// publish with a release store, as the gNB's writer
	atomic.StoreUint64((*uint64)(unsafe.Pointer(&r.mem[32])), r.pos)
}

type reports chan nsap.SensingReport

func (c reports) Report(_ *ns.GNB, m nsap.SensingReport, _ time.Time) { c <- m }
func (c reports) Failed(*ns.GNB, int, nsap.Cause)                     {}

// The sensing function on a ring in memory, as inside the gNB: it waits for
// the lower PHY's rate, sets up Ns with the gNB's identity, and when the
// SenF asks, reports the moving target of the transmitted and received
// samples (one port, 65 dB leakage, white noise) as a Level C point.
func TestRunInMemory(t *testing.T) {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	port := 38900 + rand.IntN(400)
	srv, err := ns.Listen(ns.Config{BindAddress: "127.0.0.1", Port: port, SenFName: "senf-test"}, log)
	if err != nil {
		t.Skipf("SCTP not available: %v", err)
	}
	go func() { _ = srv.Serve(ctx) }()

	const fs = 23.04e6
	g := radar.GridMu(fs, 1, 51)
	rng := rand.New(rand.NewPCG(1, 2))
	x := ofdm(g, 14*60, rng) // 30 ms
	r0, v := 300.0, -10.0
	echo := g.Echo(x, 0, len(x), 0, 3.75e9, func(t float64) float64 { return r0 + v*t }, 256)
	// the receiver: leakage 65 dB below the transmitted signal, the echo
	// 10 dB below the noise per sample, all scaled to sit well above an LSB
	const noise = 0.01
	var px float64
	for _, s := range x {
		px += float64(real(s)*real(s) + imag(s)*imag(s))
	}
	px /= float64(len(x))
	amp := float32(noise * math.Sqrt(0.1/px))  // echo power noise^2 / 10
	leak := float32(noise * 3 / math.Sqrt(px)) // leakage 10 dB above the noise, after the gain
	y := make([]complex64, len(x))
	for i := range y {
		y[i] = x[i]*complex(leak, 0) + echo[i]*complex(amp, 0) +
			complex(float32(noise/math.Sqrt2*rng.NormFloat64()), float32(noise/math.Sqrt2*rng.NormFloat64()))
	}

	rg := newRing(32 << 20)
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Options{Mu: 1, PRB: 51, Lat: 52.5, Lon: 13.4, Height: 25, SenF: "127.0.0.1", Port: port,
			Bind: "127.0.0.1", GNBID: 777, Name: "test-gnb", Retry: 200 * time.Millisecond}, rg.mem, log)
	}()
	time.Sleep(100 * time.Millisecond) // the gNB knows its rate only when the lower PHY starts
	atomic.StoreUint64((*uint64)(unsafe.Pointer(&rg.mem[24])), math.Float64bits(fs))

	deadline := time.Now().Add(5 * time.Second)
	for len(srv.GNBs()) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	gnbs := srv.GNBs()
	if len(gnbs) != 1 || gnbs[0].ID.ID != 777 {
		t.Fatalf("gNBs set up: %+v", gnbs)
	}
	const ts0 = 2304000
	slot := g.HalfSubframe()
	for i := 0; i+slot <= len(x); i += slot {
		rg.write(1, ts0+uint64(i), x[i:i+slot])
		rg.write(2, ts0+uint64(i), y[i:i+slot])
	}
	got := make(reports, 4)
	if _, _, err := srv.StartMeasurement(gnbs[0], nsap.SensingRequest{Mode: nsap.ReportingMode{Kind: nsap.ReportPeriodic, Interval: 0},
		Area: gnbs[0].Areas[0], Type: nsap.MeasurePoints}, got); err != nil {
		t.Fatal(err)
	}
	var rep nsap.SensingReport
	select {
	case rep = <-got:
	case <-time.After(10 * time.Second):
		t.Fatal("no report")
	}
	var pts []nsap.Point
	for _, tr := range rep.Results.TRPs {
		for _, p := range tr.Ports {
			pts = append(pts, p.Points...)
		}
	}
	if len(pts) == 0 {
		t.Fatal("no point reported")
	}
	best := pts[0]
	for _, p := range pts {
		if p.Power > best.Power {
			best = p
		}
	}
	rngM, vr := float64(best.Range)/10, float64(best.RadialVelocity)/100
	t.Logf("%d points; strongest at %.1f m, %.2f m/s", len(pts), rngM, vr)
	// the CPI lies within the 30 ms: the range is 299.7 to 300 m
	if math.Abs(rngM-299.85) > 2 || math.Abs(vr-v) > 0.5 {
		t.Fatalf("point at %.1f m, %.2f m/s; want about %.1f m, %.1f m/s", rngM, vr, r0, v)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop")
	}
}
