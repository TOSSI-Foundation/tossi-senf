// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Command fakegnb emulates the gNBs of a TR 38.765 Annex A UAV scenario on
// the Ns interface (internal/fakegnb): one SCTP association per site,
// Ns Setup, sensing reports of Level C points. With -truth it writes the
// true drone positions once a second for comparison with the SenF results.
// With -waveform the points come from the waveform emulation: echoes at
// every resource element and receive element, range-Doppler processing,
// CFAR and angle estimation per TRP (slower than real time for many TRPs).
package main

import (
	"context"
	"encoding/json"
	"flag"
	"log/slog"
	"math/rand/v2"
	"os"
	"os/signal"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/fakegnb"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/radar"
	"github.com/TOSSI-Foundation/tossi-senf/internal/sim"
)

func main() {
	addr := flag.String("senf", "127.0.0.1", "SenF Ns address")
	port := flag.Int("port", 38500, "SenF Ns SCTP port")
	ppid := flag.Uint("ppid", 0, "SCTP ppid")
	lat := flag.Float64("lat", 48.1, "scenario centre latitude")
	lon := flag.Float64("lon", 11.6, "scenario centre longitude")
	perSector := flag.Int("targets", 5, "drones per sector of the centre site")
	seed := flag.Uint64("seed", 1, "seed")
	calib := flag.String("calibration", "nist52", "nist52 or nist37")
	truth := flag.String("truth", "", "file for the true positions (JSON lines)")
	bind := flag.String("bind", "", "local address of the SCTP associations (needed through a NAT such as a Kubernetes Service)")
	waveform := flag.Bool("waveform", false, "make the points with the waveform emulation (docs/senf-math.md 7.4 to 7.8) instead of the Level C error model")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	radio := sim.NISTCalibrated
	if *calib == "nist37" {
		radio = sim.NISTCalibrated37
	}
	sc := sim.UMaAV(geo.Geodetic{Lat: *lat, Lon: *lon}, 500, radio)
	sc.DropTargets(rand.New(rand.NewPCG(*seed, 1)), *perSector, 500/1.7320508)
	n := fakegnb.NewNetwork(sc, time.Now(), *seed, log)
	n.PPID = uint32(*ppid)
	n.Bind = *bind
	if *waveform {
		c := radar.Baseline()
		c.TxPowerDBm = radio.TxPowerDBm
		n.Waveform = &c
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if *truth != "" {
		go writeTruth(ctx, n, *truth, log)
	}
	log.Info("fake gNBs", "sites", len(n.Sites()), "trps", len(sc.TRPs), "drones", len(sc.Targets))
	if err := n.Run(ctx, *addr, *port); err != nil {
		log.Error("fake gNBs stopped", "err", err)
		os.Exit(1)
	}
}

// writeTruth logs the true drone positions (geodetic) every second.
func writeTruth(ctx context.Context, n *fakegnb.Network, path string, log *slog.Logger) {
	f, err := os.Create(path)
	if err != nil {
		log.Error("truth file", "err", err)
		return
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			st := now.Sub(n.Start).Seconds()
			type drone struct {
				Lat, Lon, H, VE, VN, VU float64
			}
			var ds []drone
			for _, tg := range n.Scenario.Targets {
				g := n.Scenario.Frame.ENUToGeodetic(tg.At(st))
				ds = append(ds, drone{g.Lat, g.Lon, g.H, tg.Vel[0], tg.Vel[1], tg.Vel[2]})
			}
			if err := enc.Encode(map[string]any{"time": now.UTC(), "drones": ds}); err != nil {
				return
			}
		}
	}
}
