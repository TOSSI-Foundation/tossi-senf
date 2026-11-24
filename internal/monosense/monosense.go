// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package monosense is the monostatic sensing function of an OCUDU gNB
// (docs/monostatic-gnb-plan.md): it reads what the gNB transmitted and what
// its receive ports heard from the gNB's sensing tap, by radio timestamp,
// runs radar.SenseMono on the newest CPI when the SenF asks for a report,
// and sends the Level C points to the SenF over Ns.
//
// It runs either inside the gNB process (cmd/ocudu-sensing, a shared
// library the gNB loads, reading the gNB's ring in memory) or as a separate
// process beside it (sensagent -tap, reading the ring as a shared memory
// file). Whatever drives the gNB's radio (the ZMQ channel emulator, a USRP
// on the air) is invisible to it.
package monosense

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/cmplx"
	"math/rand/v2"
	"os"
	"time"

	"github.com/Shiva-Marshall/tossi-senf/internal/fakegnb"
	"github.com/Shiva-Marshall/tossi-senf/internal/fusion"
	"github.com/Shiva-Marshall/tossi-senf/internal/geo"
	"github.com/Shiva-Marshall/tossi-senf/internal/radar"
	"github.com/Shiva-Marshall/tossi-senf/internal/sensetap"
	"github.com/Shiva-Marshall/tossi-senf/internal/sim"
)

// Options configures the sensing function. The JSON names are the ones the
// gNB passes (its sensing section).
type Options struct {
	// Tap is the shared memory file of the ring (separate process). Unused
	// when the ring is given in memory (Run's mem).
	Tap string `json:"tap_file"`
	// FS is the sample rate when the ring does not carry it, Hz.
	FS  float64 `json:"srate_hz"`
	Mu  int     `json:"numerology"`
	PRB int     `json:"nof_prbs"`
	// NH, NV: the receive array, NV rows of NH columns; receive port u is
	// column u mod NH, row u / NH.
	NH int `json:"array_nh"`
	NV int `json:"array_nv"`
	// The TRP's position and boresight (degrees counter clockwise from
	// North).
	Lat        float64 `json:"latitude"`
	Lon        float64 `json:"longitude"`
	Height     float64 `json:"height_m"`
	BearingDeg float64 `json:"bearing_deg"`
	// SenF Ns endpoint and the local address of the association.
	SenF string `json:"senf_addr"`
	Port int    `json:"senf_port"`
	Bind string `json:"bind_addr"`
	// The gNB's identity on Ns.
	GNBID     int    `json:"gnb_id"`
	GNBIDBits int    `json:"gnb_id_bit_length"`
	Name      string `json:"ran_node_name"`
	// Calibration: per receive port phase corrections (degrees) and the
	// radio's fixed TX to RX delay as metres subtracted from every range.
	PortPhaseDeg []float64 `json:"port_phase_deg"`
	RangeOffset  float64   `json:"range_offset_m"`
	// Dets, when set, is a file for the detections of every CPI (JSON lines).
	Dets string `json:"dets_file"`
	Seed uint64 `json:"seed"`
	// TapWait is how long to wait for the tap file to appear.
	TapWait time.Duration `json:"-"`
	// Retry is the pause before connecting to the SenF again (default 5 s).
	Retry time.Duration `json:"-"`
}

func (o *Options) defaults() {
	if o.Mu == 0 && o.PRB == 0 {
		o.Mu, o.PRB = 1, 51
	}
	o.NH, o.NV = max(o.NH, 1), max(o.NV, 1)
	if o.Port == 0 {
		o.Port = 38500
	}
	if o.GNBID == 0 {
		o.GNBID = 411
	}
	if o.Name == "" {
		o.Name = "ocudu-mono"
	}
	if o.Seed == 0 {
		o.Seed = 1
	}
	if o.Retry == 0 {
		o.Retry = 5 * time.Second
	}
	if o.FS == 0 {
		o.FS = 23.04e6
	}
}

// sensor is the per CPI processing.
type sensor struct {
	ctx     context.Context
	cfg     radar.Config
	g       radar.Grid
	trp     radar.TRP
	at      geo.Geodetic
	bearing float64
	tx, rx  *sensetap.Stream
	last    uint64 // start of the last CPI sensed
	log     *slog.Logger
	dets    *json.Encoder
	stats   struct{ cpis, empty int }
	// portRot multiplies receive port u (the calibration of PortPhaseDeg)
	portRot     []complex64
	rangeOffset float64
}

// Run senses until ctx ends. mem, when not nil, is the gNB's ring in this
// process's memory; otherwise Options.Tap is opened. It keeps reconnecting
// to the SenF when the association fails or ends.
func Run(ctx context.Context, o Options, mem []byte, log *slog.Logger) error {
	o.defaults()
	var r *sensetap.Reader
	var err error
	if mem != nil {
		r, err = sensetap.FromMemory(mem)
	} else {
		r, err = sensetap.Open(o.Tap, o.TapWait)
	}
	if err != nil {
		return err
	}
	defer r.Close()
	// the gNB may create the ring before its lower PHY knows the rate
	for r.Srate() == 0 && mem != nil {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(20 * time.Millisecond):
		}
	}
	fs := o.FS
	if v := r.Srate(); v > 0 {
		fs = v
	}
	cfg := radar.MonoBaseline()
	cfg.Mu, cfg.NSC, cfg.NH, cfg.NV = o.Mu, 12*o.PRB, o.NH, o.NV
	cfg.SlowTime = 0.5e-3 / float64(7*(int(1)<<o.Mu))
	g := radar.GridMu(fs, o.Mu, o.PRB)
	nu := o.NH * o.NV
	at := geo.Geodetic{Lat: o.Lat, Lon: o.Lon, H: o.Height}
	bearing := o.BearingDeg * radar.Deg
	s := &sensor{ctx: ctx, cfg: cfg, g: g, trp: radar.TRP{Orient: geo.Orientation{Bearing: bearing}}, at: at, bearing: bearing,
		log: log, tx: sensetap.NewStream(1, int(2*fs)), rx: sensetap.NewStream(nu, int(2*fs)), rangeOffset: o.RangeOffset}
	for u := range nu {
		ph := 0.0
		if u < len(o.PortPhaseDeg) {
			ph = o.PortPhaseDeg[u]
		}
		s.portRot = append(s.portRot, complex64(cmplx.Rect(1, ph*math.Pi/180)))
	}
	if o.Dets != "" {
		f, err := os.Create(o.Dets)
		if err != nil {
			return err
		}
		defer f.Close()
		s.dets = json.NewEncoder(f)
	}
	log.Info("sensing: tap open", "in_process", mem != nil, "srate", fs, "mu", o.Mu, "nsc", cfg.NSC, "array", []int{o.NH, o.NV},
		"cpi_ms", math.Round(float64(g.SymbolStart(cfg.Occasions))/fs*1e4)/10)

	done := make(chan struct{})
	go func() {
		defer close(done)
		s.read(ctx, r, nu)
	}()

	sc := scenario(at, bearing, cfg)
	start := time.Now()
	for ctx.Err() == nil {
		n := fakegnb.NewNetwork(sc, start, o.Seed, log)
		n.Waveform, n.Points, n.Bind = &cfg, s.points, o.Bind
		n.IDBase, n.IDBits, n.NamePrefix = o.GNBID, o.GNBIDBits, o.Name
		log.Info("sensing: connecting to the SenF over Ns", "gnb_id", o.GNBID, "senf", fmt.Sprintf("%s:%d", o.SenF, o.Port))
		err := n.Run(ctx, o.SenF, o.Port)
		if ctx.Err() != nil {
			break
		}
		log.Warn("sensing: Ns association ended, retrying", "err", err, "in", o.Retry)
		select {
		case <-ctx.Done():
		case <-time.After(o.Retry):
		}
	}
	<-done
	log.Info("sensing: stopped", "cpis", s.stats.cpis, "empty", s.stats.empty, "lost_bytes", r.Lost, "restarts", r.Restarts)
	return nil
}

// scenario is the one site, one TRP description the Ns client needs (the
// supported area and the TRP's position).
func scenario(at geo.Geodetic, bearing float64, cfg radar.Config) *sim.Scenario {
	frame := geo.NewFrame(at)
	radio := sim.Baseline1
	radio.Fc, radio.RSPeriod, radio.MaxRange = cfg.Fc, cfg.Trs(), cfg.RMax
	sc := &sim.Scenario{Frame: frame, Radio: radio}
	sc.Sites = []sim.Site{{ID: "A0", At: at, Boresight: bearing}}
	sc.TRPs = []fusion.TRP{fusion.NewTRP("A0", frame, at, radio.Period())}
	return sc
}

// read moves the tap's records into the TX and RX streams.
func (s *sensor) read(ctx context.Context, r *sensetap.Reader, nu int) {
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
				s.log.Warn("sensing: fewer receive ports than the array", "ports", len(rec.IQ), "array", nu)
				rxWarn++
			}
			if s.rx.End() == 0 {
				// the radio's start time when the sensing was there first
				// (ZMQ: the emulator's stream position 0)
				s.log.Info("sensing: first receive record", "ts", rec.Timestamp, "ports", len(rec.IQ))
			}
			s.rx.Put(rec)
		}
		if recs == 1 {
			s.log.Info("sensing: first record", "type", rec.Type, "ts", rec.Timestamp, "channels", len(rec.IQ), "samples", len(rec.IQ[0]))
		}
	}
}

// points senses the newest complete CPI after the last one and returns its
// Level C points and its centre in radio time (seconds from the gNB's
// first sample). The radio may run slower than real time (ZMQ), so the
// requested st is not used.
func (s *sensor) points(_ float64, _ *rand.Rand) ([]fusion.Point, float64) {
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
		select {
		case <-s.ctx.Done():
			return nil, float64(s.last) / g.FS
		case <-time.After(10 * time.Millisecond):
		}
	}
	s.last = from + uint64(g.SymbolStart(s.cfg.Occasions))
	txw, ok1 := s.tx.Get(from, need)
	rxw, ok2 := s.rx.Get(from, need)
	if !ok1 || !ok2 {
		s.log.Warn("sensing: CPI not held", "from", from)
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
	leak := LeakPhases(txw[0], rxw)
	off := g.FindOffset(txw[0])
	dets, err := s.cfg.SenseMono(g, txw[0], rxw, off, 0, s.trp)
	if err != nil {
		s.log.Error("sensing: sense", "err", err)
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
		if math.Abs(geo.Wrap(d.Az-s.bearing, 2*math.Pi)) > 60*radar.Deg || s.at.H+d.Range*math.Cos(d.Zen) < 0 {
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
	s.log.Info("sensing: CPI sensed", "centre_s", round3(centre), "detections", len(dets), "points", len(pts), "leak_dB_deg", leak,
		"took", time.Since(began).Round(time.Millisecond))
	return pts, centre
}

func round3(x float64) float64 { return math.Round(x*1000) / 1000 }

// LeakPhases returns, per receive port, the direct transmit to receive
// leakage (least squares gain of the transmitted samples at zero delay) as
// [dB below the transmitted signal, phase relative to port 0 in degrees].
// On a USRP the ports' relative phases change at every tune (separate LOs);
// stable values here show the radio holds them, and they are the starting
// point of PortPhaseDeg (a corner reflector at a known angle fixes the
// rest, since the leakage path is not a far field plane wave).
func LeakPhases(tx []complex64, rx [][]complex64) [][2]float64 {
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
