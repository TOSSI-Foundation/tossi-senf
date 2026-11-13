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

	"github.com/Shiva-Marshall/tossi-senf/internal/config"
	"github.com/Shiva-Marshall/tossi-senf/internal/geo"
	"github.com/Shiva-Marshall/tossi-senf/internal/nrf"
	"github.com/Shiva-Marshall/tossi-senf/internal/ns"
	"github.com/Shiva-Marshall/tossi-senf/internal/nssource"
	"github.com/Shiva-Marshall/tossi-senf/internal/sbi"
	"github.com/Shiva-Marshall/tossi-senf/internal/service"
	"github.com/Shiva-Marshall/tossi-senf/internal/sim"
	"github.com/Shiva-Marshall/tossi-senf/internal/simsource"
)

// version is set at build time.
var version = "dev"

func main() {
	path := flag.String("config", "config/senfcfg.yaml", "configuration file")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if err := run(*path, log); err != nil {
		log.Error("senf stopped", "err", err)
		os.Exit(1)
	}
}

func run(path string, log *slog.Logger) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	log.Info("TOSSI Core SenF", "version", version, "nfInstanceId", cfg.NfInstanceID)
	tlsCfg, err := sbi.ClientTLS(cfg.Sbi.CABundle)
	if err != nil {
		return err
	}
	client := sbi.NewClient(tlsCfg)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	src, err := source(ctx, cfg, log)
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

	srv := sbi.NewServer(net.JoinHostPort(cfg.Sbi.BindAddress, strconv.Itoa(cfg.Sbi.Port)), svc.Handler(), log)
	errc := make(chan error, 1)
	go func() {
		log.Info("SBI listening", "addr", srv.Addr, "scheme", cfg.Sbi.Scheme, "apiRoot", cfg.APIRoot())
		if cfg.Sbi.Scheme == "https" {
			errc <- srv.ListenAndServeTLS(cfg.Sbi.TLSCert, cfg.Sbi.TLSKey)
		} else {
			errc <- srv.ListenAndServe()
		}
	}()
	nrfDone := make(chan struct{})
	if cfg.Nrf.Register {
		go func() {
			defer close(nrfDone)
			nrf.New(cfg, client, log).Run(ctx)
		}()
	} else {
		close(nrfDone)
		log.Info("NRF registration off; consumers use local configuration (TS 23.137 5.2.1)")
	}
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
	}
	log.Info("stopping")
	svc.Close()
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		log.Warn("SBI shutdown", "err", err)
	}
	<-nrfDone
	return nil
}

func source(ctx context.Context, cfg *config.Config, log *slog.Logger) (service.Source, error) {
	switch cfg.Source.Type {
	case "ns":
		c := cfg.Source.Ns
		name := c.SenFName
		if name == "" {
			name = "tossi-senf"
		}
		srv, err := ns.Listen(ns.Config{BindAddress: c.BindAddress, Port: c.Port, PPID: c.PPID, SenFName: name}, log)
		if err != nil {
			return nil, err
		}
		log.Info("Ns interface listening (SCTP)", "addr", srv.Addr().String(), "ppid", c.PPID)
		go func() {
			if err := srv.Serve(ctx); err != nil {
				log.Error("Ns interface stopped", "err", err)
			}
		}()
		return nssource.New(srv, log), nil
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
		log.Info("simulated sensing entities", "trps", len(sc.TRPs), "targets", len(sc.Targets))
		return simsource.New(sc, time.Now(), 1, s.Seed, time.Now), nil
	}
	return nil, fmt.Errorf("unknown source %q", cfg.Source.Type)
}
