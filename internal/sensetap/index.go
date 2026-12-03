// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package sensetap

import (
	"errors"
	"sort"
	"sync"
)

// Index follows the ring by record headers only and reads a window of
// samples by radio time on demand, from the ring itself. At a real time
// radio's rates (4 receive ports at 30.72 Msps are over 120 million samples
// a second) converting every sample as it arrives does not keep up; the
// sensing needs one CPI per report, so only that is converted.
type Index struct {
	r        *Reader
	mu       sync.Mutex
	hs       [3][]Header // per record type, in ring order
	first    [3]uint64
	end      [3]uint64 // radio time one past the newest sample
	restarts int
}

// NewIndex indexes r's records from now on.
func NewIndex(r *Reader) *Index { return &Index{r: r} }

// Scan indexes the records written since the last call and returns how
// many there were. One goroutine scans; Window may run at the same time.
func (x *Index) Scan() int {
	n := 0
	for {
		h, err := x.r.NextHeader()
		if errors.Is(err, ErrNone) {
			break
		}
		x.mu.Lock()
		if x.r.Restarts != x.restarts { // a new ring: forget the old one
			x.restarts = x.r.Restarts
			x.hs, x.first, x.end = [3][]Header{}, [3]uint64{}, [3]uint64{}
		}
		if h.Type < 3 {
			t := h.Type
			if x.end[t] == 0 {
				x.first[t] = h.Timestamp
			}
			x.hs[t] = append(x.hs[t], h)
			x.end[t] = max(x.end[t], h.Timestamp+uint64(h.Samples))
		}
		x.mu.Unlock()
		n++
	}
	if n > 0 {
		x.prune()
	}
	return n
}

// prune drops the headers of records the writer has overwritten.
func (x *Index) prune() {
	x.mu.Lock()
	defer x.mu.Unlock()
	for t := range x.hs {
		hs := x.hs[t]
		i := sort.Search(len(hs), func(i int) bool { return !x.r.lapped(hs[i].pos) })
		if i > 0 {
			x.hs[t] = append(hs[:0:0], hs[i:]...)
		}
	}
}

// First returns the radio time of the first indexed record of the type.
func (x *Index) First(typ uint32) (uint64, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.first[typ], x.end[typ] != 0
}

// End returns the radio time one past the newest indexed sample of the
// type.
func (x *Index) End(typ uint32) uint64 {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.end[typ]
}

// Channels returns the channels of the newest record of the type.
func (x *Index) Channels(typ uint32) int {
	x.mu.Lock()
	defer x.mu.Unlock()
	if hs := x.hs[typ]; len(hs) > 0 {
		return hs[len(hs)-1].Channels
	}
	return 0
}

// Window returns the samples [from, from+n) of every channel of the type's
// records, zeros where no record covers them; false when part of the
// window is not (or no longer) in the ring.
func (x *Index) Window(typ uint32, from uint64, n int) ([][]complex64, bool) {
	x.mu.Lock()
	hs := x.hs[typ]
	i := sort.Search(len(hs), func(i int) bool { return hs[i].Timestamp+uint64(hs[i].Samples) > from })
	var use []Header
	for ; i < len(hs) && hs[i].Timestamp < from+uint64(n); i++ {
		use = append(use, hs[i])
	}
	covered := len(hs) > 0 && hs[0].Timestamp <= from && x.end[typ] >= from+uint64(n)
	x.mu.Unlock()
	if !covered || len(use) == 0 {
		return nil, false
	}
	nch := use[len(use)-1].Channels
	out := make([][]complex64, nch)
	for ch := range out {
		out[ch] = make([]complex64, n)
	}
	for _, h := range use {
		a := max(h.Timestamp, from)
		b := min(h.Timestamp+uint64(h.Samples), from+uint64(n))
		for ch := 0; ch < nch && ch < h.Channels; ch++ {
			x.r.decode(h, ch, int(a-h.Timestamp), int(b-a), out[ch][a-from:b-from])
		}
	}
	// the writer may have overwritten the oldest record while it was read
	if x.r.lapped(use[0].pos) {
		return nil, false
	}
	return out, true
}
