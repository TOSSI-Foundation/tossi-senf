// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Command tapdump saves windows of an OCUDU gNB's sensing tap (shared as a
// file, sensing.tap_file or OCUDU_SENSING_TAP) for offline analysis: every
// -every seconds of radio time, the newest -window seconds of what the gNB
// transmitted and of every receive port, as complex64, one file per window
// (cpi-<radio timestamp>.c64: the TX channel, then each RX port), with
// index.json listing the windows.
package main

import (
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"time"

	"github.com/Shiva-Marshall/tossi-senf/internal/sensetap"
)

type window struct {
	File      string  `json:"file"`
	From      uint64  `json:"from"`
	Samples   int     `json:"samples"`
	RXPorts   int     `json:"rx_ports"`
	RadioTime float64 `json:"radio_time_s"`
}

func main() {
	tap := flag.String("tap", "", "the tap file")
	out := flag.String("out", "", "directory for the windows")
	n := flag.Int("n", 20, "windows to save")
	every := flag.Float64("every", 0.5, "radio seconds between windows")
	win := flag.Float64("window", 0.022, "window length, radio seconds (a CPI of 512 symbols at 30 kHz is 18.3 ms)")
	wait := flag.Duration("wait", 2*time.Minute, "how long to wait for the tap")
	flag.Parse()
	if *tap == "" || *out == "" {
		log.Fatal("tapdump: -tap and -out are needed")
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		log.Fatal(err)
	}
	r, err := sensetap.Open(*tap, *wait)
	if err != nil {
		log.Fatal(err)
	}
	defer r.Close()
	for r.Srate() == 0 {
		time.Sleep(50 * time.Millisecond)
	}
	fs := r.Srate()
	x := sensetap.NewIndex(r)
	need := int(*win * fs)
	var idx []window
	var next uint64
	sfn0, known := r.SFN0()
	for len(idx) < *n {
		if x.Scan() == 0 {
			time.Sleep(time.Millisecond)
			continue
		}
		end := min(x.End(sensetap.TX), x.End(sensetap.RX))
		if end < uint64(need) || end < next {
			continue
		}
		from := end - uint64(need)
		tx, ok1 := x.Window(sensetap.TX, from, need)
		rx, ok2 := x.Window(sensetap.RX, from, need)
		if !ok1 || !ok2 {
			continue
		}
		name := fmt.Sprintf("cpi-%d.c64", from)
		f, err := os.Create(filepath.Join(*out, name))
		if err != nil {
			log.Fatal(err)
		}
		b := make([]byte, 8*need)
		for _, ch := range append([][]complex64{tx[0]}, rx...) {
			for i, v := range ch {
				binary.LittleEndian.PutUint32(b[8*i:], math.Float32bits(real(v)))
				binary.LittleEndian.PutUint32(b[8*i+4:], math.Float32bits(imag(v)))
			}
			if _, err := f.Write(b); err != nil {
				log.Fatal(err)
			}
		}
		f.Close()
		idx = append(idx, window{File: name, From: from, Samples: need, RXPorts: len(rx), RadioTime: float64(from) / fs})
		next = end + uint64(*every*fs)
		log.Printf("tapdump: %s (%d samples, %d receive ports, radio %.3f s)", name, need, len(rx), float64(from)/fs)
	}
	first, _ := x.First(sensetap.RX)
	meta := map[string]any{"srate_hz": fs, "sfn0_radio_ts": sfn0, "sfn0_known": known, "first_rx_ts": first, "windows": idx}
	b, _ := json.MarshalIndent(meta, "", " ")
	if err := os.WriteFile(filepath.Join(*out, "index.json"), b, 0o644); err != nil {
		log.Fatal(err)
	}
}
