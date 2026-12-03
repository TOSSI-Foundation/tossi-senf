// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package sensetap reads the sensing tap of an OCUDU gNB (ocudu branch
// sensing, lib/phy/lower/sensing_tap.h): a shared memory ring of every
// transmitted and received baseband buffer with its radio timestamp.
package sensetap

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// Record types.
const (
	Pad = 0
	TX  = 1
	RX  = 2
)

const (
	headerBytes  = 4096
	recordHeader = 32
	recordMagic  = 0x53454e53
)

// Record is one baseband buffer: IQ[ch][i] at radio time Timestamp + i
// samples, scaled from int16 by 1/32767 (the ZMQ radio's float scale).
type Record struct {
	Type      uint32
	Timestamp uint64
	Seq       uint64
	IQ        [][]complex64
}

// Reader follows the ring from the moment it opens (or the start of a
// restarted gNB's ring).
type Reader struct {
	mem      []byte
	ring     []byte
	size     uint64
	pos      uint64
	SrateHz  float64
	mapped   bool
	Lost     uint64 // bytes skipped because the reader fell behind
	Restarts int
}

// Open maps the tap file read only. It waits up to wait for the gNB to
// create it.
func Open(path string, wait time.Duration) (*Reader, error) {
	deadline := time.Now().Add(wait)
	for {
		r, err := open(path)
		if err == nil || time.Now().After(deadline) {
			return r, err
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func open(path string) (*Reader, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.Size() <= headerBytes {
		return nil, fmt.Errorf("sensetap: %s has no ring yet", path)
	}
	mem, err := syscall.Mmap(int(f.Fd()), 0, int(st.Size()), syscall.PROT_READ, syscall.MAP_SHARED)
	if err != nil {
		return nil, fmt.Errorf("sensetap: mmap %s: %w", path, err)
	}
	r, err := FromMemory(mem)
	if err != nil {
		_ = syscall.Munmap(mem)
		return nil, fmt.Errorf("sensetap: %s: %w", path, err)
	}
	r.mapped = true
	return r, nil
}

// FromMemory reads a tap whose header and ring are already in this
// process's memory (the gNB's own ring, when the sensing runs inside the
// gNB process). mem must stay valid while the reader is used.
func FromMemory(mem []byte) (*Reader, error) {
	if len(mem) <= headerBytes || string(mem[:8]) != "OCSTAP01" {
		return nil, errors.New("not a sensing tap")
	}
	size := binary.LittleEndian.Uint64(mem[16:])
	if headerBytes+size > uint64(len(mem)) {
		return nil, fmt.Errorf("ring of %d bytes in %d bytes of memory", size, len(mem))
	}
	r := &Reader{mem: mem, ring: mem[headerBytes : headerBytes+size], size: size}
	r.SrateHz = r.Srate()
	r.pos = r.writePos()
	return r, nil
}

// SFN0 reads the gNB's SFN reference from the header: the radio time
// (samples) at which SFN 0, slot 0 starts in the transmitted signal, and
// whether the gNB has written it (header version 2 on).
func (r *Reader) SFN0() (int64, bool) {
	if atomic.LoadUint32((*uint32)(unsafe.Pointer(&r.mem[56]))) == 0 {
		return 0, false
	}
	return int64(atomic.LoadUint64((*uint64)(unsafe.Pointer(&r.mem[48])))), true
}

// Srate reads the sample rate from the header now: 0 until the gNB's lower
// PHY has started (the gNB may create the ring before it knows the rate).
func (r *Reader) Srate() float64 {
	return math.Float64frombits(atomic.LoadUint64((*uint64)(unsafe.Pointer(&r.mem[24]))))
}

// Close unmaps the file (a reader of FromMemory leaves the memory alone).
func (r *Reader) Close() error {
	if !r.mapped {
		return nil
	}
	return syscall.Munmap(r.mem)
}

func (r *Reader) writePos() uint64 {
	return atomic.LoadUint64((*uint64)(unsafe.Pointer(&r.mem[32])))
}

// ErrNone means no complete record is waiting.
var ErrNone = errors.New("sensetap: no record")

// Header is a record without its samples: what and where they are.
type Header struct {
	Type      uint32
	Timestamp uint64
	Seq       uint64
	Samples   int
	Channels  int
	pos       uint64 // the record's ring position (monotonic)
}

// recordLen is the record's length in the ring.
func (h Header) recordLen() uint64 {
	return recordHeader + (uint64(h.Channels*h.Samples*4)+7)&^7
}

// NextHeader advances over the next record and returns its header without
// reading its samples, or ErrNone when the reader has caught up. A reader
// more than one ring behind skips to the newest data (Lost).
func (r *Reader) NextHeader() (Header, error) {
	for {
		w := r.writePos()
		if w < r.pos { // the gNB restarted and began a new ring
			r.pos = 0
			r.Restarts++
			continue
		}
		if w == r.pos {
			return Header{}, ErrNone
		}
		if w-r.pos > r.size-r.size/4 {
			r.Lost += w - r.pos
			r.pos = w
			continue
		}
		off := r.pos % r.size
		if r.size-off < recordHeader {
			r.pos += r.size - off
			continue
		}
		h := r.ring[off : off+recordHeader]
		if binary.LittleEndian.Uint32(h) != recordMagic {
			r.Lost += w - r.pos
			r.pos = w
			continue
		}
		typ := binary.LittleEndian.Uint32(h[4:])
		if typ == Pad {
			r.pos += r.size - off
			continue
		}
		hd := Header{Type: typ, Timestamp: binary.LittleEndian.Uint64(h[8:]), Samples: int(binary.LittleEndian.Uint32(h[16:])),
			Channels: int(binary.LittleEndian.Uint32(h[20:])), Seq: binary.LittleEndian.Uint64(h[24:]), pos: r.pos}
		if off+hd.recordLen() > r.size {
			r.Lost += w - r.pos
			r.pos = w
			continue
		}
		r.pos += hd.recordLen()
		return hd, nil
	}
}

// lapped reports whether the writer may have overwritten the record at pos
// (the same margin as the reader keeps).
func (r *Reader) lapped(pos uint64) bool {
	return r.writePos()-pos > r.size-r.size/4
}

// decode converts samples [i0, i0+n) of channel ch of the record h into
// out (int16 scaled by 1/32767).
func (r *Reader) decode(h Header, ch, i0, n int, out []complex64) {
	b := r.ring[h.pos%r.size+recordHeader+uint64((ch*h.Samples+i0)*4):]
	for i := range n {
		p := b[i*4:]
		out[i] = complex(float32(int16(binary.LittleEndian.Uint16(p)))/32767, float32(int16(binary.LittleEndian.Uint16(p[2:])))/32767)
	}
}

// Next returns the next record with its samples, or ErrNone when the
// reader has caught up. A reader more than one ring behind skips to the
// newest data (Lost).
func (r *Reader) Next() (Record, error) {
	for {
		h, err := r.NextHeader()
		if err != nil {
			return Record{}, err
		}
		rec := Record{Type: h.Type, Timestamp: h.Timestamp, Seq: h.Seq, IQ: make([][]complex64, h.Channels)}
		for ch := range rec.IQ {
			rec.IQ[ch] = make([]complex64, h.Samples)
			r.decode(h, ch, 0, h.Samples, rec.IQ[ch])
		}
		// the writer may have lapped the record while it was copied
		if r.lapped(h.pos) {
			r.Lost += r.writePos() - r.pos
			r.pos = r.writePos()
			continue
		}
		return rec, nil
	}
}

// Stream holds the newest samples of one direction by radio timestamp,
// per channel; gaps between records are zeros.
type Stream struct {
	mu  sync.Mutex
	buf [][]complex64
	end uint64 // one past the newest sample held
	n   uint64
}

// NewStream holds n samples of nch channels.
func NewStream(nch, n int) *Stream {
	s := &Stream{n: uint64(n), buf: make([][]complex64, nch)}
	for i := range s.buf {
		s.buf[i] = make([]complex64, n)
	}
	return s
}

// Channels returns the number of channels.
func (s *Stream) Channels() int { return len(s.buf) }

// End returns the radio time one past the newest sample.
func (s *Stream) End() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.end
}

// Put stores a record's samples (channels beyond the stream's are ignored).
func (s *Stream) Put(rec Record) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ns := uint64(len(rec.IQ[0]))
	// zero a gap between the held samples and this record
	if rec.Timestamp > s.end && s.end > 0 {
		for t := s.end; t < rec.Timestamp && t < s.end+s.n; t++ {
			for ch := range s.buf {
				s.buf[ch][t%s.n] = 0
			}
		}
	}
	for ch := range s.buf {
		if ch >= len(rec.IQ) {
			break
		}
		for i, v := range rec.IQ[ch] {
			s.buf[ch][(rec.Timestamp+uint64(i))%s.n] = v
		}
	}
	s.end = max(s.end, rec.Timestamp+ns)
}

// Get copies the samples [from, from+n) of every channel, if held.
func (s *Stream) Get(from uint64, n int) ([][]complex64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if from+uint64(n) > s.end || s.end-from > s.n {
		return nil, false
	}
	out := make([][]complex64, len(s.buf))
	for ch := range out {
		out[ch] = make([]complex64, n)
		for i := range out[ch] {
			out[ch][i] = s.buf[ch][(from+uint64(i))%s.n]
		}
	}
	return out, true
}
