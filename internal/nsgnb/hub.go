// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nsgnb

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// hub runs the sensor while any measurement runs and hands every
// measurement the newest result: one sensing chain serves all of them.
type hub struct {
	s     Sensor
	log   *slog.Logger
	mu    sync.Mutex
	users int
	stop  context.CancelFunc
	hist  []numbered     // the newest results, oldest first
	n     uint64         // results so far
	ch    chan struct{}  // closed when a result arrives
	at    time.Time      // when the last result arrived (or sensing began)
	wg    sync.WaitGroup // the sensing goroutine
}

type numbered struct {
	Result
	seq uint64
}

func newHub(s Sensor, log *slog.Logger) *hub {
	return &hub{s: s, log: log, ch: make(chan struct{})}
}

// acquire starts the sensor for a new measurement.
func (h *hub) acquire() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.users++
	if h.users > 1 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.stop, h.at = cancel, time.Now()
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		h.run(ctx)
	}()
}

// release stops the sensor when no measurement needs it.
func (h *hub) release() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.users--
	if h.users == 0 && h.stop != nil {
		h.stop()
		h.stop = nil
	}
}

func (h *hub) run(ctx context.Context) {
	for ctx.Err() == nil {
		res, err := h.s.Sense(ctx)
		if err != nil {
			if ctx.Err() == nil {
				h.log.Warn("nsgnb: sensing", "err", err)
				select {
				case <-ctx.Done():
				case <-time.After(100 * time.Millisecond):
				}
			}
			continue
		}
		h.mu.Lock()
		h.at = time.Now()
		h.n++
		h.hist = append(h.hist, numbered{res, h.n})
		if len(h.hist) > keep {
			h.hist = h.hist[len(h.hist)-keep:]
		}
		close(h.ch)
		h.ch = make(chan struct{})
		h.mu.Unlock()
	}
}

func (h *hub) seq() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.n
}

// keep is how many results the hub holds for measurements that must see
// every one (event triggered).
const keep = 16

// next waits for a result newer than after: the newest one, or with every
// the oldest one not yet seen (so that no result is skipped while it is
// held).
func (h *hub) next(ctx context.Context, stop <-chan struct{}, after uint64, every bool) (numbered, bool) {
	for {
		h.mu.Lock()
		if h.n > after && len(h.hist) > 0 {
			r := h.hist[len(h.hist)-1]
			if every {
				for _, x := range h.hist {
					if x.seq > after {
						r = x
						break
					}
				}
			}
			h.mu.Unlock()
			return r, true
		}
		ch := h.ch
		h.mu.Unlock()
		select {
		case <-ctx.Done():
			return numbered{}, false
		case <-stop:
			return numbered{}, false
		case <-ch:
		}
	}
}

// stale reports how long the running sensor has given no result.
func (h *hub) stale() time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.users == 0 {
		return 0
	}
	return time.Since(h.at)
}

// drain waits until the measurements have let go of the sensor (up to
// 10 s) and the sensing has stopped.
func (h *hub) drain() {
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		h.mu.Lock()
		idle := h.users == 0
		h.mu.Unlock()
		if idle {
			break
		}
	}
	h.wg.Wait()
}
