// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Command sensagent is the waveform level sensing agent next to an OCUDU
// gNB with a ZMQ radio (docs/senf-plan.md phase 7b): it relays the gNB's
// downlink samples to the UE and uses them as the transmitted sensing
// waveform.
package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"flag"
	"log/slog"
	"math"
	"os"
	"os/signal"
	"runtime/pprof"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/fakegnb"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/monosense"
	"github.com/TOSSI-Foundation/tossi-senf/internal/radar"
)

func main() {
	listen := flag.String("listen", "tcp://127.0.0.1:2100", "ZMQ address the UE's rx_port connects to")
	gnb := flag.String("gnb", "tcp://127.0.0.1:2000", "the gNB's ZMQ tx_port")
	capture := flag.String("capture", "", "write this many relayed samples (see -samples) to the file as complex float32, then keep relaying")
	samples := flag.Int("samples", 23040*200, "samples to capture (default 200 ms at 23.04 Msps)")
	captureFrom := flag.Float64("capture-from", 0, "start capturing this many seconds of radio time after the start")
	cpuprof := flag.String("cpuprofile", "", "write a CPU profile of -replay to this file")
	replayFile := flag.String("replay", "", "run one CPI of time domain sensing on this capture (complex float32) and exit")
	skip := flag.Float64("skip", 0.05, "seconds into the capture for -replay")
	atT := flag.Float64("at", 0, "radio time of the drones' positions for -replay with -targets")
	ovs := flag.Int("ovs", 0, "range oversampling for -replay (0: the configuration's)")
	senf := flag.String("senf", "", "SenF Ns address: sense the relayed downlink and report to the SenF over Ns")
	port := flag.Int("port", 38500, "SenF Ns SCTP port")
	bind := flag.String("bind", "", "local address of the SCTP association")
	lat := flag.Float64("lat", 52.520008, "cell latitude (the lab ZMQ test cell)")
	lon := flag.Float64("lon", 13.404954, "cell longitude")
	height := flag.Float64("height", 25, "antenna height above the ellipsoid, m")
	bearing := flag.Float64("bearing", 0, "sector boresight, degrees counter clockwise from North")
	drones := flag.Int("targets", 3, "emulated drones in the sector")
	seed := flag.Uint64("seed", 1, "seed")
	truth := flag.String("truth", "", "file for the true drone states (JSON lines)")
	alone := flag.String("standalone", "", "no UE: serve the gNB's uplink on this address (its rx_port) and pull the downlink from -gnb")
	monoOn := flag.Bool("mono", false, "with -standalone: answer the gNB's uplink with the monostatic channel of its own downlink (echoes of -targets drones, leakage, noise) instead of zeros")
	iso := flag.Float64("iso", 65, "with -mono: transmit to receive isolation, dB")
	txDBm := flag.Float64("txpower", 46, "with -mono: transmit power the downlink samples stand for, dBm")
	nf := flag.Float64("nf", 7, "with -mono: receiver noise figure, dB")
	gain := flag.Float64("gain", 8, "with -mono: transmit and receive antenna gain, dBi")
	fc := flag.Float64("fc", 3.75e9, "with -mono: carrier frequency, Hz")
	fs := flag.Float64("fs", 23.04e6, "with -mono: sample rate, Hz")
	agc := flag.Float64("agc", -15, "with -mono: receiver gain control, leakage plus noise at this many dB of full scale (0: off)")
	tapPath := flag.String("tap", "", "sidecar mode: read the OCUDU sensing tap (shared memory file), sense monostatically and report to -senf over Ns")
	mu := flag.Int("mu", 1, "with -tap: numerology (SCS 15 kHz 2^mu)")
	prb := flag.Int("prb", 51, "with -tap: resource blocks of the carrier")
	nh := flag.Int("nh", 1, "receive array columns (the gNB's receive ports, nv rows of nh): the sidecar's array (-tap) and the emulator's ports (-standalone; port u on the -standalone TCP port + 100 u)")
	nv := flag.Int("nv", 1, "receive array rows (see -nh)")
	rangeOffset := flag.Float64("rangeoffset", 0, "with -tap: metres subtracted from every range (the radio's fixed TX to RX delay; calibrate with a reflector at a known distance)")
	portPhase := flag.String("portphase", "", "with -tap: receive port phase corrections in degrees, comma separated (calibration)")
	dumpDir := flag.String("dump", "", "with -tap: directory for every sensed CPI's samples as given to the radar (offline analysis)")
	detsPath := flag.String("dets", "", "with -tap: file for the detections of every CPI (JSON lines, radio time)")
	sionnaPaths := flag.String("sionna", "", "with -mono: apply the echo paths of a Sionna RT sensing run (tools/sionna/export_paths.py) instead of -targets drones; the leakage is the run's computed coupling plus -sionna-isolation")
	sionnaIso := flag.Float64("sionna-isolation", 0, "with -sionna: extra TX to RX isolation on top of the run's coupling, dB")
	ulCapture := flag.String("ulcapture", "", "with -mono: write -samples receive samples from -capture-from on to this file (complex float32)")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	if *replayFile != "" {
		if *cpuprof != "" {
			pf, perr := os.Create(*cpuprof)
			if perr == nil && pprof.StartCPUProfile(pf) == nil {
				defer pprof.StopCPUProfile()
			}
		}
		if err := replay(*replayFile, *skip, 1, *ovs, *drones, *atT); err != nil {
			log.Error("replay", "err", err)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *tapPath != "" {
		err := monosense.Run(ctx, monosense.Options{Tap: *tapPath, FS: *fs, Mu: *mu, PRB: *prb, NH: *nh, NV: *nv,
			Lat: *lat, Lon: *lon, Height: *height, BearingDeg: *bearing, Seed: *seed,
			SenF: *senf, Bind: *bind, Port: *port, Dets: *detsPath, DumpDir: *dumpDir, TapWait: 60 * time.Second,
			PortPhaseDeg: parseFloats(*portPhase), RangeOffset: *rangeOffset}, nil, log)
		if err != nil && ctx.Err() == nil {
			log.Error("sidecar", "err", err)
			os.Exit(1)
		}
		return
	}
	type runner interface {
		run(context.Context, func([]complex64)) error
		close()
	}
	var t runner
	var err error
	if *alone != "" {
		var s *standalone
		if s, err = newStandalone(ctx, *gnb, *alone, *nh**nv); err == nil && *monoOn {
			c := newCell(geo.Geodetic{Lat: *lat, Lon: *lon, H: *height}, *bearing*radar.Deg, *drones, *seed, radar.TDBaseline())
			s.mono = newMono(c, *fs, *fc, *iso, *txDBm, *nf, *gain, *seed)
			s.mono.setArray(*nh, *nv, *bearing*radar.Deg)
			s.mono.agcDBFS = *agc
			if *sionnaPaths != "" {
				run, serr := loadSionna(*sionnaPaths)
				if serr != nil {
					log.Error("sionna", "err", serr)
					os.Exit(1)
				}
				if math.Abs(run.CarrierHz-*fc) > 1 {
					log.Warn("sionna: the run's carrier differs from -fc; using the run's", "run_hz", run.CarrierHz, "fc", *fc)
				}
				s.mono.fc = run.CarrierHz
				s.mono.sionna, s.mono.drones, s.mono.amp0 = run, nil, nil
				s.mono.leak = math.Pow(10, (run.CouplingDB-*sionnaIso)/20)
				g := run.rxGeodetic()
				log.Info("sionna: echo paths of a Sionna RT run", "file", *sionnaPaths, "steps", len(run.Steps), "duration_s", run.Duration,
					"coupling_db", run.CouplingDB, "extra_isolation_db", *sionnaIso, "statics", len(run.Statics),
					"rx_lat", g.Lat, "rx_lon", g.Lon, "rx_height_m", g.H)
			}
			if *truth != "" {
				tf, terr := os.Create(*truth)
				if terr != nil {
					log.Error("truth", "err", terr)
					os.Exit(1)
				}
				defer tf.Close()
				s.mono.truth = json.NewEncoder(tf)
			}
			if *ulCapture != "" {
				uf, uerr := os.Create(*ulCapture)
				if uerr != nil {
					log.Error("ulcapture", "err", uerr)
					os.Exit(1)
				}
				defer uf.Close()
				s.mono.capW, s.mono.capFrom, s.mono.capLeft = uf, int64(*captureFrom**fs), *samples
			}
			log.Info("monostatic channel", "drones", len(c.drones), "iso_dB", *iso, "txpower_dBm", *txDBm, "fc", *fc, "fs", *fs)
			defer func() { log.Info("monostatic channel stopped", "idle_samples", s.idle) }()
		}
		t = s
	} else {
		t, err = newTap(ctx, *listen, *gnb)
	}
	if err != nil {
		log.Error("radio link", "err", err)
		os.Exit(1)
	}
	defer t.close()
	var f *os.File
	if *capture != "" {
		if f, err = os.Create(*capture); err != nil {
			log.Error("capture", "err", err)
			os.Exit(1)
		}
		defer f.Close()
	}
	total, msgs := 0, 0
	var seen int64
	start := time.Now()
	var rg *ring
	if *senf != "" {
		rg = newRing(int(0.5 * 23.04e6))
		cfg := radar.TDBaseline()
		c := newCell(geo.Geodetic{Lat: *lat, Lon: *lon, H: *height}, *bearing*radar.Deg, *drones, *seed, cfg)
		c.ring, c.log = rg, log
		n := fakegnb.NewNetwork(c.sc, start, *seed, log)
		n.Waveform, n.Points, n.Bind = &cfg, c.points, *bind
		n.IDBase, n.NamePrefix = 411, "ocudu-zmq-sensing"
		if *truth != "" {
			go writeTruth(ctx, c, start, *truth, log)
		}
		go func() {
			if err := n.Run(ctx, *senf, *port); err != nil && ctx.Err() == nil {
				log.Error("Ns", "err", err)
			}
		}()
		log.Info("sensing agent", "gnb_id", 411, "cell", c.at, "drones", len(c.drones), "senf", *senf)
	}
	relayed := int64(0)
	sink := func(x []complex64) {
		msgs++
		if rg != nil {
			rg.push(x)
			// pace the radio to real time: radio time = wall time since start
			relayed += int64(len(x))
			if d := time.Until(start.Add(time.Duration(float64(relayed) / 23.04e6 * float64(time.Second)))); d > 0 {
				time.Sleep(d)
			}
		}
		if msgs == 1 {
			log.Info("first samples from the gNB", "per_message", len(x))
		}
		skipped := int64(*captureFrom * 23.04e6)
		seen += int64(len(x))
		if f != nil && total < *samples && seen > skipped {
			if over := seen - skipped; over < int64(len(x)) {
				x = x[int64(len(x))-over:]
			}
			n := min(len(x), *samples-total)
			b := make([]byte, 8*n)
			for i := 0; i < n; i++ {
				binary.LittleEndian.PutUint32(b[8*i:], math.Float32bits(real(x[i])))
				binary.LittleEndian.PutUint32(b[8*i+4:], math.Float32bits(imag(x[i])))
			}
			if _, err := f.Write(b); err != nil {
				log.Error("capture write", "err", err)
			}
			if total += n; total >= *samples {
				log.Info("capture written", "samples", total, "messages", msgs)
			}
		}
	}
	log.Info("radio link running", "standalone", *alone, "ue", *listen, "gnb", *gnb)
	if err := t.run(ctx, sink); err != nil && ctx.Err() == nil {
		log.Error("tap stopped", "err", err)
		os.Exit(1)
	}
}

// parseFloats parses comma separated numbers ("" gives none).
func parseFloats(s string) []float64 {
	var out []float64
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f == "" {
			continue
		}
		v, err := strconv.ParseFloat(f, 64)
		if err != nil {
			slog.Error("not a number", "value", f)
			os.Exit(2)
		}
		out = append(out, v)
	}
	return out
}
