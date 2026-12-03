// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package sensetap

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// writer mirrors lib/phy/lower/sensing_tap.cpp of the OCUDU branch.
type writer struct {
	mem       []byte
	ring      []byte
	size, pos uint64
	seq       uint64
}

func newWriter(t *testing.T, path string, ring uint64) *writer {
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(int64(headerBytes + ring)); err != nil {
		t.Fatal(err)
	}
	mem, err := syscall.Mmap(int(f.Fd()), 0, int(headerBytes+ring), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		t.Fatal(err)
	}
	copy(mem, "OCSTAP01")
	binary.LittleEndian.PutUint32(mem[8:], 1)
	binary.LittleEndian.PutUint32(mem[12:], headerBytes)
	binary.LittleEndian.PutUint64(mem[16:], ring)
	binary.LittleEndian.PutUint64(mem[24:], math.Float64bits(23.04e6))
	return &writer{mem: mem, ring: mem[headerBytes:], size: ring}
}

func (w *writer) write(typ uint32, ts uint64, iq [][]int16) {
	nch, ns := len(iq), len(iq[0])/2
	data := uint64(nch * ns * 4)
	n := recordHeader + (data+7)&^7
	off := w.pos % w.size
	if off+n > w.size {
		if w.size-off >= recordHeader {
			binary.LittleEndian.PutUint32(w.ring[off:], recordMagic)
			binary.LittleEndian.PutUint32(w.ring[off+4:], Pad)
		}
		w.pos += w.size - off
		off = 0
	}
	h := w.ring[off:]
	binary.LittleEndian.PutUint32(h, recordMagic)
	binary.LittleEndian.PutUint32(h[4:], typ)
	binary.LittleEndian.PutUint64(h[8:], ts)
	binary.LittleEndian.PutUint32(h[16:], uint32(ns))
	binary.LittleEndian.PutUint32(h[20:], uint32(nch))
	binary.LittleEndian.PutUint64(h[24:], w.seq)
	w.seq++
	p := off + recordHeader
	for _, c := range iq {
		for _, v := range c {
			binary.LittleEndian.PutUint16(w.ring[p:], uint16(v))
			p += 2
		}
	}
	w.pos += n
	atomic.StoreUint64((*uint64)(unsafe.Pointer(&w.mem[32])), w.pos)
}

// samples returns ns samples of nch channels: I = ts + i (mod 30000), Q =
// -channel.
func samples(ts uint64, nch, ns int) [][]int16 {
	iq := make([][]int16, nch)
	for ch := range iq {
		iq[ch] = make([]int16, 2*ns)
		for i := 0; i < ns; i++ {
			iq[ch][2*i] = int16((ts + uint64(i)) % 30000)
			iq[ch][2*i+1] = int16(-ch)
		}
	}
	return iq
}

func TestTapWrapAndStream(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tap")
	w := newWriter(t, path, 1<<16) // 64 KiB: wraps every few records
	r, err := Open(path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if r.SrateHz != 23.04e6 {
		t.Fatalf("srate %g", r.SrateHz)
	}
	tx, rx := NewStream(1, 20000), NewStream(2, 20000)
	var ts uint64 = 1000
	for i := 0; i < 40; i++ {
		ns := 1000 + 37*i
		w.write(TX, ts, samples(ts, 1, ns))
		w.write(RX, ts, samples(ts, 2, ns))
		for {
			rec, err := r.Next()
			if err == ErrNone {
				break
			}
			want := uint32(TX)
			if len(rec.IQ) == 2 {
				want = RX
			}
			if rec.Type != want || rec.Timestamp != ts {
				t.Fatalf("record type %d ts %d, want %d %d", rec.Type, rec.Timestamp, want, ts)
			}
			if rec.Type == TX {
				tx.Put(rec)
			} else {
				rx.Put(rec)
			}
		}
		ts += uint64(ns)
	}
	if r.Lost != 0 {
		t.Fatalf("lost %d bytes", r.Lost)
	}
	got, ok := rx.Get(ts-5000, 5000)
	if !ok {
		t.Fatal("last 5000 samples not held")
	}
	for i, v := range got[1] {
		wantI := float32(int16((ts-5000+uint64(i))%30000)) / 32767
		if real(v) != wantI || imag(v) != float32(-1)/32767 {
			t.Fatalf("sample %d: %v", i, v)
		}
	}
	if _, ok := tx.Get(ts-30000, 100); ok {
		t.Fatal("samples older than the stream returned")
	}
	// a reader that falls behind more than the ring skips to the newest data
	for i := 0; i < 100; i++ {
		w.write(TX, ts, samples(ts, 1, 2000))
		ts += 2000
	}
	if _, err := r.Next(); err != ErrNone && r.Lost == 0 {
		t.Fatal("overrun not detected")
	}
	if r.Lost == 0 {
		t.Fatal("overrun not counted")
	}
}

// A reader of the gNB's own memory (sensing inside the gNB process) sees
// the rate once the lower PHY writes it, and the records written after it
// was created.
func TestFromMemory(t *testing.T) {
	w := newWriter(t, filepath.Join(t.TempDir(), "tap"), 1<<16)
	binary.LittleEndian.PutUint64(w.mem[24:], 0) // the rate is not known yet
	r, err := FromMemory(w.mem)
	if err != nil {
		t.Fatal(err)
	}
	if r.Srate() != 0 {
		t.Fatalf("srate %g before the lower PHY", r.Srate())
	}
	binary.LittleEndian.PutUint64(w.mem[24:], math.Float64bits(30.72e6))
	if r.Srate() != 30.72e6 {
		t.Fatalf("srate %g", r.Srate())
	}
	w.write(RX, 500, samples(500, 4, 300))
	rec, err := r.Next()
	if err != nil || rec.Timestamp != 500 || len(rec.IQ) != 4 || len(rec.IQ[3]) != 300 {
		t.Fatalf("record %v %d ports, err %v", rec.Timestamp, len(rec.IQ), err)
	}
	if _, err := FromMemory(w.mem[:100]); err == nil {
		t.Fatal("short memory accepted")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if w.mem[0] != 'O' { // Close left the gNB's memory mapped
		t.Fatal("memory changed")
	}
}

// The index reads windows by radio time from the ring itself, across
// record boundaries, and refuses windows the writer has overwritten.
func TestIndexWindow(t *testing.T) {
	w := newWriter(t, filepath.Join(t.TempDir(), "tap"), 1<<20) // 1 MiB
	r, err := FromMemory(w.mem)
	if err != nil {
		t.Fatal(err)
	}
	x := NewIndex(r)
	var ts uint64 = 5000
	for i := 0; i < 20; i++ {
		ns := 700 + 13*i
		w.write(TX, ts, samples(ts, 1, ns))
		w.write(RX, ts, samples(ts, 4, ns))
		ts += uint64(ns)
	}
	if n := x.Scan(); n != 40 {
		t.Fatalf("scanned %d records", n)
	}
	if first, ok := x.First(RX); !ok || first != 5000 {
		t.Fatalf("first %d", first)
	}
	if x.End(RX) != ts || x.Channels(RX) != 4 || x.Channels(TX) != 1 {
		t.Fatalf("end %d channels %d %d", x.End(RX), x.Channels(RX), x.Channels(TX))
	}
	from, n := ts-3000, 2500 // spans several records
	win, ok := x.Window(RX, from, n)
	if !ok || len(win) != 4 {
		t.Fatalf("window not held: %v", ok)
	}
	for ch := range win {
		for i, v := range win[ch] {
			if real(v) != float32(int16((from+uint64(i))%30000))/32767 || imag(v) != float32(-ch)/32767 {
				t.Fatalf("ch %d sample %d: %v", ch, i, v)
			}
		}
	}
	if _, ok := x.Window(RX, ts-100, 200); ok {
		t.Fatal("window past the newest sample held")
	}
	// the writer laps the ring: the old window is gone, a new one is held
	for i := 0; i < 80; i++ {
		w.write(RX, ts, samples(ts, 4, 1000))
		ts += 1000
		if i%10 == 9 {
			x.Scan()
		}
	}
	if _, ok := x.Window(RX, from, n); ok {
		t.Fatal("overwritten window held")
	}
	if _, ok := x.Window(RX, ts-2000, 1500); !ok {
		t.Fatal("newest window not held")
	}
}
