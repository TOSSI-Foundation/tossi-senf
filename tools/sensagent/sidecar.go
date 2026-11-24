// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"math/cmplx"
	"math/rand/v2"
	"os"
	"sync"
	"time"

	"github.com/Shiva-Marshall/tossi-senf/internal/fakegnb"
	"github.com/Shiva-Marshall/tossi-senf/internal/fusion"
	"github.com/Shiva-Marshall/tossi-senf/internal/geo"
	"github.com/Shiva-Marshall/tossi-senf/internal/radar"
	"github.com/Shiva-Marshall/tossi-senf/internal/sensetap"
)

// sidecar is the gNB's monostatic sensing function beside an OCUDU gNB with
// the sensing tap (docs/monostatic-gnb-plan.md, phase 3): it reads what the
// gNB transmitted and what its receive ports heard, by radio timestamp,
// runs radar.SenseMono per CPI and reports the Level C points to the SenF
// over Ns. Whatever drives the gNB's radio (the ZMQ channel emulator, a
// USRP on the air) is invisible to it.
type sidecar struct {
	cfg   radar.Config
	g     radar.Grid
	trp   radar.TRP
	tx    *sensetap.Stream
	rx    *sensetap.Stream
	mu    sync.Mutex
	last  uint64 // start of the last CPI sensed
	log   *slog.Logger
	dets  *json.Encoder
	c     *cell
	stats struct{ cpis, empty int }
	// portRot multiplies receive port u (the calibration of -portphase)
	portRot     []complex64
	rangeOffset float64
}

type sidecarOpts struct {
	tap            string
	fs             float64
	mu, prb        int
	nh, nv         int
	at             geo.Geodetic
	bearing        float64
	seed           uint64
	senf, bind     string
	port           int
	detsPath       string
	portPhaseDeg   []float64 // per receive port correction, degrees (calibration)
	rangeOffset    float64   // m, subtracted from every range (the radio's fixed TX to RX delay, calibration)
	maxWaitTap     time.Duration
	startupTimeout time.Duration
}

func runSidecar(ctx context.Context, o sidecarOpts, log *slog.Logger) error {
	r, err := sensetap.Open(o.tap, o.maxWaitTap)
	if err != nil {
		return err
	}
	defer r.Close()
	fs := o.fs
	if r.SrateHz > 0 {
		fs = r.SrateHz
	}
	cfg := radar.MonoBaseline()
	cfg.Mu, cfg.NSC, cfg.NH, cfg.NV = o.mu, 12*o.prb, o.nh, o.nv
	cfg.SlowTime = 0.5e-3 / float64(7*int(1)<<o.mu)
	g := radar.GridMu(fs, o.mu, o.prb)
	nu := o.nh * o.nv
	s := &sidecar{cfg: cfg, g: g, trp: radar.TRP{Orient: geo.Orientation{Bearing: o.bearing}}, log: log,
		tx: sensetap.NewStream(1, int(2*fs)), rx: sensetap.NewStream(nu, int(2*fs))}
	s.c = newCell(o.at, o.bearing, 0, o.seed, cfg)
	s.rangeOffset = o.rangeOffset
	for u := range nu {
		ph := 0.0
		if u < len(o.portPhaseDeg) {
			ph = o.portPhaseDeg[u]
		}
		s.portRot = append(s.portRot, complex64(cmplx.Rect(1, ph*math.Pi/180)))
	}
	if o.detsPath != "" {
		f, err := os.Create(o.detsPath)
		if err != nil {
			return err
		}
		defer f.Close()
		s.dets = json.NewEncoder(f)
	}
	log.Info("sidecar: tap open", "file", o.tap, "srate", fs, "mu", o.mu, "nsc", cfg.NSC, "array", []int{o.nh, o.nv},
		"cpi_ms", math.Round(float64(g.SymbolStart(cfg.Occasions))/fs*1e4)/10)

	// read the tap
	go func() {
		var recs, rxWarn int
		for ctx.Err() == nil {
			rec, err := r.Next()
			if errors.Is(err, sensetap.ErrNone) {
				time.Sleep(200 * time.Microsecond)
				continue
			}
			recs++
			switch rec.Type {
			case sensetap.TX:
				s.tx.Put(rec)
			case sensetap.RX:
				if len(rec.IQ) < nu && rxWarn == 0 {
					log.Warn("sidecar: fewer receive ports than the array", "ports", len(rec.IQ), "array", nu)
					rxWarn++
				}
				if s.rx.End() == 0 {
					// the radio's start time when the sidecar was there first
					// (ZMQ: the emulator's stream position 0)
					log.Info("sidecar: first receive record", "ts", rec.Timestamp, "ports", len(rec.IQ))
				}
				s.rx.Put(rec)
			}
			if recs == 1 {
				log.Info("sidecar: first record", "type", rec.Type, "ts", rec.Timestamp, "channels", len(rec.IQ), "samples", len(rec.IQ[0]))
			}
		}
	}()

	start := time.Now()
	n := fakegnb.NewNetwork(s.c.sc, start, o.seed, log)
	n.Waveform, n.Points, n.Bind = &cfg, s.points, o.bind
	n.IDBase, n.NamePrefix = 411, "ocudu-mono"
	log.Info("sidecar: Ns", "gnb_id", 411, "senf", o.senf)
	err = n.Run(ctx, o.senf, o.port)
	log.Info("sidecar: stopped", "cpis", s.stats.cpis, "empty", s.stats.empty, "lost_bytes", r.Lost, "restarts", r.Restarts)
	return err
}

// points senses the newest complete CPI after the last one and returns its
// Level C points and its centre in radio time (seconds from the gNB's
// first sample). The radio may run slower than real time (ZMQ), so the
// requested st is not used.
func (s *sidecar) points(_ float64, _ *rand.Rand) ([]fusion.Point, float64) {
	g := s.g
	hs := g.HalfSubframe()
	need := g.SymbolStart(s.cfg.Occasions) + 2*hs
	var from uint64
	for {
		end := min(s.tx.End(), s.rx.End())
		if end > uint64(need) && end-uint64(need) > s.last {
			from = end - uint64(need)
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.last = from + uint64(g.SymbolStart(s.cfg.Occasions))
	txw, ok1 := s.tx.Get(from, need)
	rxw, ok2 := s.rx.Get(from, need)
	if !ok1 || !ok2 {
		s.log.Warn("sidecar: CPI not held", "from", from)
		return nil, float64(from) / g.FS
	}
	began := time.Now()
	for u, r := range s.portRot {
		if r != 1 && u < len(rxw) {
			for i := range rxw[u] {
				rxw[u][i] *= r
			}
		}
	}
	leak := leakPhases(txw[0], rxw)
	off := g.FindOffset(txw[0])
	dets, err := s.cfg.SenseMono(g, txw[0], rxw, off, 0, s.trp)
	if err != nil {
		s.log.Error("sidecar: sense", "err", err)
		return nil, float64(from) / g.FS
	}
	s.stats.cpis++
	if len(dets) == 0 {
		s.stats.empty++
	}
	centre := float64(from+uint64(off+g.SymbolStart(s.cfg.Occasions/2))) / g.FS
	var pts []fusion.Point
	var logged []map[string]float64
	for i := range dets {
		dets[i].Range -= s.rangeOffset
	}
	for _, d := range dets {
		logged = append(logged, map[string]float64{"r": round3(d.Range), "vr": round3(d.Vr), "az": round3(d.Az / radar.Deg),
			"zen": round3(d.Zen / radar.Deg), "snr_db": round3(10 * math.Log10(d.SNR))})
		if math.Abs(geo.Wrap(d.Az-s.c.bearing, 2*math.Pi)) > 60*radar.Deg || s.c.at.H+d.Range*math.Cos(d.Zen) < 0 {
			continue
		}
		pts = append(pts, fusion.Point{
			TRP: 0, Range: d.Range, Az: d.Az, Zen: d.Zen, Vr: d.Vr,
			SigR: d.SigR, SigAz: d.SigAz, SigZen: d.SigZen, SigVr: d.SigVr, Power: d.SNR,
		})
	}
	if s.dets != nil {
		_ = s.dets.Encode(map[string]any{"t": round3(centre), "dets": logged})
	}
	s.log.Info("sidecar: CPI sensed", "centre_s", round3(centre), "detections", len(dets), "points", len(pts), "leak_dB_deg", leak,
		"took", time.Since(began).Round(time.Millisecond))
	return pts, centre
}

func round3(x float64) float64 { return math.Round(x*1000) / 1000 }

// leakPhases returns, per receive port, the direct transmit to receive
// leakage (least squares gain of the transmitted samples at zero delay) as
// [dB below the transmitted signal, phase relative to port 0 in degrees].
// On a USRP the ports' relative phases change at every tune (separate LOs);
// stable values here show the radio holds them, and they are the starting
// point of -portphase (a corner reflector at a known angle fixes the rest,
// since the leakage path is not a far field plane wave).
func leakPhases(tx []complex64, rx [][]complex64) [][2]float64 {
	var xx float64
	for _, v := range tx {
		xx += float64(real(v)*real(v) + imag(v)*imag(v))
	}
	if xx == 0 {
		return nil
	}
	out := make([][2]float64, len(rx))
	var ref complex128
	for u, y := range rx {
		var xy complex128
		for i, v := range y {
			xy += complex128(v) * cmplx.Conj(complex128(tx[i]))
		}
		gain := xy / complex(xx, 0)
		if u == 0 {
			ref = gain
		}
		out[u] = [2]float64{round3(-20 * math.Log10(cmplx.Abs(gain))), round3(cmplx.Phase(gain*cmplx.Conj(ref)) * 180 / math.Pi)}
	}
	return out
}
