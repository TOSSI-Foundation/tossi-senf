// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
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
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"math/cmplx"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/fusion"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/nsgnb"
	"github.com/TOSSI-Foundation/tossi-senf/internal/radar"
	"github.com/TOSSI-Foundation/tossi-senf/internal/sensetap"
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
	// SCTP ppid of NsAP (not assigned by IANA yet) and the DSCP of the
	// association's packets (0: unmarked).
	PPID uint32 `json:"ppid"`
	DSCP int    `json:"dscp"`
	// The gNB's identity on Ns: its PLMN (MCC and MNC digits, for example
	// "00101"), gNB ID and name.
	PLMN      string `json:"plmn"`
	GNBID     int    `json:"gnb_id"`
	GNBIDBits int    `json:"gnb_id_bit_length"`
	Name      string `json:"ran_node_name"`
	// The supported sensing area sent in Ns Setup: a circle of this radius
	// around the TRP (m) and an altitude band (m above the ellipsoid).
	AreaRadius float64 `json:"area_radius_m"`
	AreaMinAlt float64 `json:"area_min_altitude_m"`
	AreaMaxAlt float64 `json:"area_max_altitude_m"`
	// PosUncertainty is the 68 % uncertainty of the TRP position, m.
	PosUncertainty float64 `json:"position_uncertainty_m"`
	// Calibration: per receive port phase corrections (degrees) and the
	// radio's fixed TX to RX delay as metres subtracted from every range.
	PortPhaseDeg []float64 `json:"port_phase_deg"`
	RangeOffset  float64   `json:"range_offset_m"`
	// Dets, when set, is a file for the detections of every CPI (JSON lines).
	Dets string `json:"dets_file"`
	// DumpDir, when set, receives every sensed CPI's transmitted and
	// received samples as given to the radar, for offline analysis.
	DumpDir string `json:"dump_dir"`
	Seed    uint64 `json:"seed"`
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
	if o.PLMN == "" {
		o.PLMN = "00101"
	}
	if o.AreaRadius == 0 {
		o.AreaRadius = 1000
	}
	if o.AreaMinAlt == 0 && o.AreaMaxAlt == 0 {
		o.AreaMinAlt, o.AreaMaxAlt = -100, 1000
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
	cfg     radar.Config
	g       radar.Grid
	trp     radar.TRP
	at      geo.Geodetic
	bearing float64
	idx     *sensetap.Index // the ring's records by radio time; a CPI is read from the ring when needed
	last    uint64          // start of the last CPI sensed
	log     *slog.Logger
	dets    *json.Encoder
	stats   struct{ cpis, empty int }
	// portRot multiplies receive port u (the calibration of PortPhaseDeg)
	portRot     []complex64
	rangeOffset float64
	tapr        *sensetap.Reader
	start       time.Time // radio time 0 on the wall clock (the NTP time of the reports)
	sfnChecked  bool
	dumpDir     string
	dumped      []map[string]any
	warnedSFN   bool
}

// Run senses until ctx ends. mem, when not nil, is the gNB's ring in this
// process's memory; otherwise Options.Tap is opened. It keeps reconnecting
// to the SenF when the association fails or ends.
func Run(ctx context.Context, o Options, mem []byte, log *slog.Logger) error {
	log = log.With("part", "sensing")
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
	s := &sensor{cfg: cfg, g: g, trp: radar.TRP{Orient: geo.Orientation{Bearing: bearing}}, at: at, bearing: bearing,
		log: log, idx: sensetap.NewIndex(r), rangeOffset: o.RangeOffset}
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
	log.Info("Sensing tap open", "in_process", mem != nil, "srate", fs, "mu", o.Mu, "nsc", cfg.NSC, "array", []int{o.NH, o.NV},
		"cpi_ms", math.Round(float64(g.SymbolStart(cfg.Occasions))/fs*1e4)/10)

	done := make(chan struct{})
	go func() {
		defer close(done)
		s.read(ctx, r, nu)
	}()

	plmn, err := PLMNBCD(o.PLMN)
	if err != nil {
		return err
	}
	s.tapr, s.start, s.dumpDir = r, time.Now(), o.DumpDir
	ncfg := nsgnb.Config{
		SenF: o.SenF, Port: o.Port, Bind: o.Bind, PPID: o.PPID, DSCP: o.DSCP,
		PLMN: plmn, GNBID: uint32(o.GNBID), IDBits: o.GNBIDBits, Name: o.Name,
		Supported: CircleArea(at, o.AreaRadius, o.AreaMinAlt, o.AreaMaxAlt),
		TRPs:      []nsgnb.TRP{{At: at, Bearing: bearing, PosUncertainty: o.PosUncertainty, UnambiguousVr: cfg.Period()}},
		Retry:     o.Retry,
	}
	log.Info("Ns to the SenF", "gnb_id", o.GNBID, "plmn", o.PLMN, "name", o.Name, "senf", fmt.Sprintf("%s:%d", o.SenF, o.Port))
	if err := nsgnb.Run(ctx, ncfg, s, log); err != nil {
		log.Error("Ns association to the SenF ended", "err", err)
	}
	<-done
	log.Info("Sensing stopped", "cpis", s.stats.cpis, "empty", s.stats.empty, "lost_bytes", r.Lost, "restarts", r.Restarts)
	return nil
}

// read moves the tap's records into the TX and RX streams. A panic stops
// the reading (and so the sensing), never the gNB.
func (s *sensor) read(ctx context.Context, r *sensetap.Reader, nu int) {
	defer func() {
		if p := recover(); p != nil {
			s.log.Error("tap reader stopped", "panic", p, "stack", string(debug.Stack()))
		}
	}()
	logged := false
	for ctx.Err() == nil {
		if s.idx.Scan() == 0 {
			time.Sleep(200 * time.Microsecond)
			continue
		}
		if first, ok := s.idx.First(sensetap.RX); ok && !logged {
			// the radio's start time when the sensing was there first
			// (ZMQ: the emulator's stream position 0)
			logged = true
			ports := s.idx.Channels(sensetap.RX)
			s.log.Info("first receive record", "ts", first, "ports", ports)
			if ports < nu {
				s.log.Warn("fewer receive ports than the array", "ports", ports, "array", nu)
			}
		}
	}
}

// Sense senses the newest complete CPI after the last one and returns its
// Level C points stamped with the SFN and slot of the CPI's centre
// (nsgnb.Sensor).
func (s *sensor) Sense(ctx context.Context) (nsgnb.Result, error) {
	pts, centre, err := s.points(ctx)
	if err != nil {
		return nsgnb.Result{}, err
	}
	return nsgnb.Result{Points: pts, Time: s.timeStamp(centre)}, nil
}

// points senses the newest complete CPI after the last one and returns its
// Level C points and its centre in radio time (samples). The radio may run
// slower than real time (ZMQ).
func (s *sensor) points(ctx context.Context) ([]fusion.Point, uint64, error) {
	g := s.g
	hs := g.HalfSubframe()
	need := g.SymbolStart(s.cfg.Occasions) + 2*hs
	var from uint64
	for {
		end := min(s.idx.End(sensetap.TX), s.idx.End(sensetap.RX))
		if end > uint64(need) && end-uint64(need) > s.last {
			from = end - uint64(need)
			break
		}
		select {
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
	s.last = from + uint64(g.SymbolStart(s.cfg.Occasions))
	txw, ok1 := s.idx.Window(sensetap.TX, from, need)
	rxw, ok2 := s.idx.Window(sensetap.RX, from, need)
	if !ok1 || !ok2 {
		return nil, 0, fmt.Errorf("sensing: CPI at %d not held", from)
	}
	began := time.Now()
	for u, r := range s.portRot {
		if r != 1 && u < len(rxw) {
			for i := range rxw[u] {
				rxw[u][i] *= r
			}
		}
	}
	if s.dumpDir != "" {
		s.dump(from, txw, rxw)
	}
	leak := LeakPhases(txw[0], rxw)
	// the symbol grid: the gNB's own (SFN 0 reference of the tap, exact)
	// when it gives it; FindOffset, from the cyclic prefixes, can lock a
	// few symbols or samples off (on the Sionna bench in 2 CPIs of 3), and a
	// misaligned FFT window leaves the leakage in the map
	off := g.FindOffset(txw[0])
	if sfn0, ok := s.tapr.SFN0(); ok {
		hs := int64(g.HalfSubframe())
		off = int(((sfn0-int64(from))%hs + hs) % hs)
	}
	dets, err := s.cfg.SenseMono(g, txw[0], rxw, off, 0, s.trp)
	if err != nil {
		return nil, 0, err
	}
	if !s.sfnChecked {
		s.sfnChecked = true
		s.checkSFN(txw[0], from)
	}
	s.stats.cpis++
	if len(dets) == 0 {
		s.stats.empty++
	}
	centreTS := from + uint64(off+g.SymbolStart(s.cfg.Occasions/2))
	centre := float64(centreTS) / g.FS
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
	s.log.Info("CPI sensed", "centre_s", round3(centre), "detections", len(dets), "points", len(pts), "leak_dB_deg", leak,
		"took", time.Since(began).Round(time.Millisecond))
	return pts, centreTS, nil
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

// dump writes one CPI's windows (TX channel, then every receive port, as
// complex64) and the index of the windows so far.
func (s *sensor) dump(from uint64, tx, rx [][]complex64) {
	if err := os.MkdirAll(s.dumpDir, 0o755); err != nil {
		s.log.Warn("CPI dump not written", "err", err)
		s.dumpDir = ""
		return
	}
	name := fmt.Sprintf("cpi-%d.c64", from)
	f, err := os.Create(filepath.Join(s.dumpDir, name))
	if err != nil {
		s.log.Warn("CPI dump not written", "err", err)
		return
	}
	defer f.Close()
	n := len(tx[0])
	b := make([]byte, 8*n)
	for _, ch := range append([][]complex64{tx[0]}, rx...) {
		for i, v := range ch {
			binary.LittleEndian.PutUint32(b[8*i:], math.Float32bits(real(v)))
			binary.LittleEndian.PutUint32(b[8*i+4:], math.Float32bits(imag(v)))
		}
		_, _ = f.Write(b)
	}
	s.dumped = append(s.dumped, map[string]any{"file": name, "from": from, "samples": n, "rx_ports": len(rx), "radio_time_s": float64(from) / s.g.FS})
	first, _ := s.idx.First(sensetap.RX)
	sfn0, known := s.tapr.SFN0()
	meta, _ := json.MarshalIndent(map[string]any{"srate_hz": s.g.FS, "sfn0_radio_ts": sfn0, "sfn0_known": known, "first_rx_ts": first, "windows": s.dumped}, "", " ")
	_ = os.WriteFile(filepath.Join(s.dumpDir, "index.json"), meta, 0o644)
}
