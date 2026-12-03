// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package logger

import (
	"bytes"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"testing"

	tossilog "github.com/TOSSI-Foundation/Tossi-libs/util/logger"
	"go.uber.org/zap/zapcore"
)

func TestALineIsATossiCoreLine(t *testing.T) {
	var out bytes.Buffer
	log := NewTo("SENF", slog.LevelInfo, &out, false)
	nrf := log.With("part", "nrf")
	nrf.Info("registered in the NRF", "nf_instance", "c0ffee", "supi", "imsi-001010100007488")
	nrf.Warn("heartbeat failed", "err", errors.New("connection refused"))
	log.Debug("not shown below INFO")

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("%d lines, want 2:\n%s", len(lines), out.String())
	}
	// 2026-11-26 09:12:04.511  SENF   NRF       INFO   Registered in the NRF  nf_instance=c0ffee supi=***7488
	if !regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\.\d{3}  SENF   NRF       INFO   Registered in the NRF  nf_instance=c0ffee`).MatchString(lines[0]) {
		t.Fatalf("not a TossiCore line: %q", lines[0])
	}
	if !strings.Contains(lines[0], "supi=***7488") || strings.Contains(lines[0], "0010101000074") {
		t.Fatalf("identity not masked: %q", lines[0])
	}
	if !strings.Contains(lines[1], "WARN") || !strings.Contains(lines[1], `error="connection refused"`) ||
		!strings.Contains(lines[1], "logger_test.go") {
		t.Fatalf("warn line: %q (want the error key and the code location)", lines[1])
	}
}

// The gNB's sensing library writes GNB lines; the last part given is the category, and "gNB ..." keeps its case.
func TestTheGNBLibraryLines(t *testing.T) {
	var out bytes.Buffer
	log := NewTo("GNB", ParseLevel("debug"), &out, false).With("part", "sensing").With("part", "ns")
	log.Debug("gNB set up", "gnb", 411)
	log.WithGroup("trp").Info("CPI sensed", "id", 3, slog.Group("pos", "lat", 28.6))
	s := out.String()
	for _, want := range []string{"  GNB    NS        DEBUG  gNB set up  gnb=411", "INFO   CPI sensed  trp.id=3 trp.pos.lat=28.6"} {
		if !strings.Contains(s, want) {
			t.Fatalf("%q not in\n%s", want, s)
		}
	}
}

// LogStart, LogReady and StartStatus of Tossi-libs write through Sugar as SENF MAIN lines.
func TestSugarWritesTheSameLines(t *testing.T) {
	var out bytes.Buffer
	log := NewTo("SENF", slog.LevelInfo, &out, false)
	tossilog.LogStart(Sugar(log), "SENF")
	if !regexp.MustCompile(`  SENF   MAIN      INFO   TossiCore SENF starting  version=\S+ build=\S+ go=go\S+ times=UTC`).MatchString(out.String()) {
		t.Fatalf("start line: %q", out.String())
	}
	if ParseLevel("nonsense") != slog.LevelInfo || zapLevel(slog.LevelError) != zapcore.ErrorLevel || capital("") != "" || mask("") != "-" {
		t.Fatal("helpers")
	}
}
