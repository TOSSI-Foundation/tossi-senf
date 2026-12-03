// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

// The SenF's KPIs on GET /metrics (Prometheus text format), as every TossiCore NF publishes its own (the AMF and SMF on
// 9089): the same numbers as its status line — AF subscriptions, gNBs on Ns, measurements — so an NMS reads the core's
// state from the core's own interface. SENF_METRICS_ADDR sets the address (default :9089; "off" turns it off).

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"
)

func metricsText(numbers []any) string {
	var b strings.Builder
	b.WriteString("# HELP senf_up The SenF is running.\n# TYPE senf_up gauge\nsenf_up 1\n")
	for i := 0; i+1 < len(numbers); i += 2 {
		k, ok := numbers[i].(string)
		if !ok || k == "" {
			continue
		}
		name := "senf_" + strings.ReplaceAll(k, "-", "_")
		fmt.Fprintf(&b, "# TYPE %s gauge\n%s %v\n", name, name, numbers[i+1])
	}
	return b.String()
}

func serveMetrics(ctx context.Context, numbers func() []any, log *slog.Logger) {
	addr := os.Getenv("SENF_METRICS_ADDR")
	if addr == "" {
		addr = ":9089"
	}
	if addr == "off" {
		return
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		_, _ = w.Write([]byte(metricsText(numbers())))
	})
	mux.HandleFunc("GET /rounds", func(w http.ResponseWriter, r *http.Request) {
		var rounds any = []any{}
		if senfRounds != nil {
			rounds = senfRounds()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"rounds": rounds})
	})
	mux.HandleFunc("GET /gnbs", func(w http.ResponseWriter, r *http.Request) {
		list := []gnbView{}
		if nsGNBs != nil {
			list = viewGNBs(nsGNBs())
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"gnbs": list})
	})
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	log.Info("KPIs served", "addr", addr, "path", "/metrics")
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Warn("KPI server stopped", "err", err)
	}
}
