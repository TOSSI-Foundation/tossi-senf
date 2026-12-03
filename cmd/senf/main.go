// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Command senf is the TOSSI Core Sensing Function (TS 23.137).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	tossilog "github.com/TOSSI-Foundation/Tossi-libs/util/logger"
	"github.com/TOSSI-Foundation/tossi-senf/internal/config"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/logger"
	"github.com/TOSSI-Foundation/tossi-senf/internal/nrf"
	"github.com/TOSSI-Foundation/tossi-senf/internal/ns"
	"github.com/TOSSI-Foundation/tossi-senf/internal/nssource"
	"github.com/TOSSI-Foundation/tossi-senf/internal/sbi"
	"github.com/TOSSI-Foundation/tossi-senf/internal/service"
	"github.com/TOSSI-Foundation/tossi-senf/internal/sim"
	"github.com/TOSSI-Foundation/tossi-senf/internal/simsource"
)

func main() {
	path := flag.String("config", "config/senfcfg.yaml", "configuration file")
	flag.Parse()
	if err := run(*path); err != nil {
		logger.New("SENF", slog.LevelInfo).Error("SenF stopped", "err", err)
		os.Exit(1)
	}
}

func run(path string) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	// TossiCore lines (Tossi-libs util/logger), as every TossiCore NF: "TossiCore SENF starting", "... ready" once
	// in service, "... status" every TOSSI_STATUS_INTERVAL
	log := logger.New("SENF", logger.ParseLevel(cfg.Logging.Level))
	sugar := logger.Sugar(log)
	tossilog.LogStart(sugar, "SENF")
	log.Info("Configuration loaded", "nf_instance", cfg.NfInstanceID, "source", cfg.Source.Type, "nrf_register", cfg.Nrf.Register,
		"log_level", cfg.Logging.Level)
	tlsCfg, err := sbi.ClientTLS(cfg.Sbi.CABundle)
	if err != nil {
		return err
	}
	client := sbi.NewClient(tlsCfg)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	src, srcNumbers, err := source(ctx, cfg, log)
	if err != nil {
		return err
	}
	scfg := service.DefaultConfig()
	scfg.APIRoot = cfg.APIRoot()
	scfg.Auth = cfg.AuthTable()
	scfg.Fusion = *cfg.Processing
	scfg.Track = cfg.TrackConfig()
	scfg.Confidence = float64(cfg.Sensing.ConfidencePercent) / 100
	scfg.MeasurementInterval = cfg.MeasurementInterval()
	scfg.OneTimeRounds = cfg.Sensing.OneTimeRounds
	svc := service.New(scfg, src, client, log)
	tossilog.StartStatus(sugar, "SENF", func() []any { return append(svc.StatusNumbers(), srcNumbers()...) })
	senfRounds = func() any { return svc.Rounds() }                                                 // GET /rounds: the echo points, for the NMS's Range-Doppler view
	go serveMetrics(ctx, func() []any { return append(svc.StatusNumbers(), srcNumbers()...) }, log) // its KPIs, as every TossiCore NF
	ready := func(keysAndValues ...any) {
		tossilog.LogReady(sugar, "SENF", append([]any{"sbi", cfg.APIRoot(), "source", cfg.Source.Type}, keysAndValues...)...)
	}

	srv := sbi.NewServer(net.JoinHostPort(cfg.Sbi.BindAddress, strconv.Itoa(cfg.Sbi.Port)), svc.Handler(), log)
	errc := make(chan error, 1)
	log.With("part", "sbi").Info("SBI server starting", "addr", srv.Addr, "scheme", cfg.Sbi.Scheme, "api_root", cfg.APIRoot())
	go func() {
		if cfg.Sbi.Scheme == "https" {
			errc <- srv.ListenAndServeTLS(cfg.Sbi.TLSCert, cfg.Sbi.TLSKey)
		} else {
			errc <- srv.ListenAndServe()
		}
	}()
	nrfDone := make(chan struct{})
	if cfg.Nrf.Register {
		c, err := nrf.New(cfg, client, log) // a profile that cannot be built stops the start
		if err != nil {
			return fmt.Errorf("NRF profile: %w", err)
		}
		go func() {
			defer close(nrfDone)
			c.Registered = func(hb time.Duration) { ready("nf_instance", cfg.NfInstanceID, "heartbeat_s", int(hb.Seconds())) }
			c.Run(ctx)
		}()
	} else {
		close(nrfDone)
		log.Info("NRF registration off; consumers use local configuration (TS 23.137 5.2.1)")
		ready("nrf_register", false)
	}
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
	}
	log.Info("SenF stopping")
	svc.Shutdown(5 * time.Second) // every AF told its subscription ended, so none waits for a SenF that is gone
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		log.Warn("SBI connections still open at shutdown, closed", "err", err)
	}
	<-nrfDone
	return nil
}

// source returns the sensing entities of the configuration and the numbers they add to the status line.
func source(ctx context.Context, cfg *config.Config, log *slog.Logger) (service.Source, func() []any, error) {
	switch cfg.Source.Type {
	case "ns":
		c := cfg.Source.Ns
		name := c.SenFName
		if name == "" {
			name = "tossi-senf"
		}
		srv, err := ns.Listen(ns.Config{BindAddress: c.BindAddress, Port: c.Port, PPID: c.PPID, SenFName: name}, log)
		if err != nil {
			return nil, nil, err
		}
		nslog := log.With("part", "ns")
		nslog.Info("Ns interface listening (SCTP)", "addr", srv.Addr().String(), "ppid", c.PPID)
		go func() {
			if err := srv.Serve(ctx); err != nil {
				nslog.Error("Ns interface stopped", "err", err)
			}
		}()
		nsGNBs = srv.GNBs // GET /gnbs: the gNBs sensing for this SenF, for the NMS
		return nssource.New(srv, log), srv.StatusNumbers, nil
	case "sim":
		s := cfg.Source.Sim
		radio := sim.NISTCalibrated
		if s.Calibration == "nist37" {
			radio = sim.NISTCalibrated37
		}
		isd := s.ISD
		if isd == 0 {
			isd = 500
		}
		n := s.TargetsPerSector
		if n == 0 {
			n = 5
		}
		sc := sim.UMaAV(geo.Geodetic{Lat: s.Lat, Lon: s.Lon}, isd, radio)
		sc.DropTargets(rand.New(rand.NewPCG(s.Seed, 1)), n, isd/1.7320508)
		log.With("part", "sensing").Info("Simulated sensing entities", "trps", len(sc.TRPs), "targets", len(sc.Targets))
		return simsource.New(sc, time.Now(), 1, s.Seed, time.Now), func() []any { return nil }, nil
	}
	return nil, nil, fmt.Errorf("unknown source %q", cfg.Source.Type)
}
