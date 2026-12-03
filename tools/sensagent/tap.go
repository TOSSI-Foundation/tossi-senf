// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-zeromq/zmq4"
)

// tap relays the downlink of an OCUDU gNB with a ZMQ radio to the UE and
// hands every relayed sample to sink. The ZMQ radio is a REQ/REP pair per
// direction: the receiver (UE) sends a request, the transmitter (gNB)
// answers with interleaved little endian float32 I/Q. The tap binds a REP
// socket for the UE (its rx_port points here) and connects a REQ socket to
// the gNB's tx_port, so the UE gets exactly the gNB's samples, in order.
type tap struct {
	ue, gnb zmq4.Socket
}

func newTap(ctx context.Context, listen, gnb string) (*tap, error) {
	t := &tap{ue: zmq4.NewRep(ctx), gnb: zmq4.NewReq(ctx)}
	if err := t.ue.Listen(listen); err != nil {
		return nil, fmt.Errorf("tap listen %s: %w", listen, err)
	}
	if err := t.gnb.Dial(gnb); err != nil {
		return nil, fmt.Errorf("tap dial %s: %w", gnb, err)
	}
	return t, nil
}

func (t *tap) close() {
	_ = t.ue.Close()
	_ = t.gnb.Close()
}

// run relays until ctx ends or a socket fails.
func (t *tap) run(ctx context.Context, sink func([]complex64)) error {
	for ctx.Err() == nil {
		req, err := t.ue.Recv()
		if err != nil {
			return fmt.Errorf("from UE: %w", err)
		}
		if err = t.gnb.Send(req); err != nil {
			return fmt.Errorf("to gNB: %w", err)
		}
		rep, err := t.gnb.Recv()
		if err != nil {
			return fmt.Errorf("from gNB: %w", err)
		}
		if err := t.ue.Send(rep); err != nil {
			return fmt.Errorf("to UE: %w", err)
		}
		if sink != nil {
			sink(decodeIQ(rep.Bytes()))
		}
	}
	return ctx.Err()
}

// decodeIQ reads interleaved little endian float32 I/Q.
func decodeIQ(b []byte) []complex64 {
	out := make([]complex64, len(b)/8)
	for i := range out {
		re := math.Float32frombits(binary.LittleEndian.Uint32(b[8*i:]))
		im := math.Float32frombits(binary.LittleEndian.Uint32(b[8*i+4:]))
		out[i] = complex(re, im)
	}
	return out
}

// standalone stands in for both radio peers of a gNB that runs without a
// UE (OCUDU test mode): it requests the downlink from the gNB's tx_port and
// answers the gNB's uplink requests on rxListen with idle samples (zeros),
// so the gNB's sample clock keeps running.
type standalone struct {
	dl  zmq4.Socket   // REQ to the gNB's tx_port
	uls []zmq4.Socket // REP for the gNB's rx_port, rx_port1, ... (port u listens on the first's TCP port + 100 u)
	// mono, when set, answers the uplink with the monostatic channel of
	// the transmitted samples instead of zeros (mono.go)
	mono *mono
	// idle counts the uplink samples answered with zeros because the
	// transmitted samples were not there yet (the gNB waits for its receive
	// side before it transmits further, at the start)
	idle int
}

func newStandalone(ctx context.Context, gnbTx, rxListen string, ports int) (*standalone, error) {
	s := &standalone{dl: zmq4.NewReq(ctx)}
	for u := range max(1, ports) {
		addr, err := portPlus(rxListen, 100*u)
		if err != nil {
			return nil, err
		}
		ul := zmq4.NewRep(ctx)
		if err := ul.Listen(addr); err != nil {
			return nil, fmt.Errorf("uplink listen %s: %w", addr, err)
		}
		s.uls = append(s.uls, ul)
	}
	if err := s.dl.Dial(gnbTx); err != nil {
		return nil, fmt.Errorf("downlink dial %s: %w", gnbTx, err)
	}
	return s, nil
}

// portPlus returns the ZMQ address tcp://host:port with port + d.
func portPlus(addr string, d int) (string, error) {
	i := strings.LastIndex(addr, ":")
	p, err := strconv.Atoi(addr[i+1:])
	if i < 0 || err != nil {
		return "", fmt.Errorf("ZMQ address %q has no port", addr)
	}
	return addr[:i+1] + strconv.Itoa(p+d), nil
}

func (s *standalone) close() {
	_ = s.dl.Close()
	for _, ul := range s.uls {
		_ = ul.Close()
	}
}

// lead is how far, in samples, the idle uplink may run ahead of the
// downlink: the gNB reads its receive block before it sends the matching
// transmit block, so the uplink must lead, by a bounded amount (4 ms).
const lead = 4 * 23040

// run pulls the downlink into sink and serves idle uplink paced by it: the
// uplink sample count never exceeds the downlink count plus lead, so the
// gNB's receive side neither starves nor overflows.
func (s *standalone) run(ctx context.Context, sink func([]complex64)) error {
	errc := make(chan error, 2+len(s.uls))
	var mu sync.Mutex
	cond := sync.NewCond(&mu)
	var dlTotal, ulTotal int
	go func() {
		<-ctx.Done()
		cond.Broadcast()
	}()
	// ports 1 and up answer with the chunks port 0 computed for them
	more := make([]chan []byte, len(s.uls))
	for u := 1; u < len(s.uls); u++ {
		more[u] = make(chan []byte, 256)
		go func() {
			for ctx.Err() == nil {
				if _, err := s.uls[u].Recv(); err != nil {
					errc <- fmt.Errorf("uplink %d request: %w", u, err)
					return
				}
				var b []byte
				select {
				case b = <-more[u]:
				case <-ctx.Done():
					return
				}
				if err := s.uls[u].Send(zmq4.NewMsg(b)); err != nil {
					errc <- fmt.Errorf("uplink %d answer: %w", u, err)
					return
				}
			}
		}()
	}
	go func() {
		for ctx.Err() == nil {
			if _, err := s.uls[0].Recv(); err != nil {
				errc <- fmt.Errorf("uplink request: %w", err)
				return
			}
			mu.Lock()
			from, n, echo := ulTotal, 0, false
			if s.mono != nil {
				// the echo of sample k needs the transmitted samples to
				// k + monoAhead: wait for them, up to 200 ms
				for wait := 0; dlTotal-monoAhead-ulTotal <= 0 && ctx.Err() == nil && wait < 2000; wait++ {
					mu.Unlock()
					time.Sleep(100 * time.Microsecond)
					mu.Lock()
				}
				if n = min(23040, dlTotal-monoAhead-ulTotal); n > 0 {
					echo = true
				}
			}
			for !echo && dlTotal+lead-ulTotal <= 0 && ctx.Err() == nil {
				cond.Wait()
			}
			if !echo {
				n = min(23040, dlTotal+lead-ulTotal)
				if s.mono != nil {
					s.idle += n
				}
			}
			ulTotal += n
			mu.Unlock()
			bs := make([][]byte, len(s.uls))
			for u := range bs {
				bs[u] = make([]byte, 8*n)
			}
			if echo {
				for u, y := range s.mono.receive(int64(from), n) {
					if u >= len(bs) {
						break
					}
					for i, v := range y {
						binary.LittleEndian.PutUint32(bs[u][8*i:], math.Float32bits(real(v)))
						binary.LittleEndian.PutUint32(bs[u][8*i+4:], math.Float32bits(imag(v)))
					}
				}
			}
			for u := 1; u < len(bs); u++ {
				select {
				case more[u] <- bs[u]:
				case <-ctx.Done():
					return
				}
			}
			if err := s.uls[0].Send(zmq4.NewMsg(bs[0])); err != nil {
				errc <- fmt.Errorf("uplink answer: %w", err)
				return
			}
		}
	}()
	go func() {
		for ctx.Err() == nil {
			if err := s.dl.Send(zmq4.NewMsg([]byte{0})); err != nil {
				errc <- fmt.Errorf("downlink request: %w", err)
				return
			}
			rep, err := s.dl.Recv()
			if err != nil {
				errc <- fmt.Errorf("downlink: %w", err)
				return
			}
			x := decodeIQ(rep.Bytes())
			if s.mono != nil {
				s.mono.push(x)
			}
			mu.Lock()
			dlTotal += len(x)
			mu.Unlock()
			cond.Broadcast()
			if sink != nil {
				sink(x)
			}
		}
	}()
	if s.mono != nil {
		// the stream positions (radio time, samples) every 2 s
		go func() {
			tk := time.NewTicker(2 * time.Second)
			defer tk.Stop()
			for ctx.Err() == nil {
				select {
				case <-tk.C:
				case <-ctx.Done():
					return
				}
				mu.Lock()
				d, u, i := dlTotal, ulTotal, s.idle
				mu.Unlock()
				slog.Info("monostatic streams", "dl", d, "ul", u, "dl_minus_ul", d-u, "idle", i)
			}
		}()
	}
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
