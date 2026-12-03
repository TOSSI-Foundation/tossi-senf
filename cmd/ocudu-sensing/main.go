// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Command ocudu-sensing is the gNB's monostatic sensing function
// (internal/monosense) as a shared library that the OCUDU gNB loads into its
// own process (OCUDU branch sensing, apps/services/sensing): the gNB hands
// it its sensing tap ring in memory and its configuration, and it senses
// and talks Ns to the SenF on its own goroutines. The gNB's real time
// threads never call into Go; they only write the ring.
//
// Build:
//
//	go build -buildmode=c-shared -o libsenf_sensing.so ./cmd/ocudu-sensing
//
// C interface (libsenf_sensing.h, generated):
//
//	int  senf_sensing_start(void* ring, uint64_t size, const char* config_json);
//	void senf_sensing_stop(void);
package main

/*
#include <stdint.h>
*/
import "C"

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"runtime"
	"sync"
	"time"
	"unsafe"

	tossilog "github.com/TOSSI-Foundation/Tossi-libs/util/logger"
	"github.com/TOSSI-Foundation/tossi-senf/internal/logger"
	"github.com/TOSSI-Foundation/tossi-senf/internal/monosense"
	"github.com/TOSSI-Foundation/tossi-senf/internal/sensetap"
)

// config is monosense.Options plus what belongs to the library.
type config struct {
	monosense.Options
	// LogFile receives the sensing log (default: standard output), as TossiCore lines with the NF column GNB.
	LogFile string `json:"log_file"`
	// LogLevel is debug, info (default), warn or error.
	LogLevel string `json:"log_level"`
	// Threads bounds the Go threads running sensing code at once
	// (GOMAXPROCS; default 4), so the sensing leaves the gNB's cores alone.
	Threads int `json:"threads"`
}

var (
	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
	logOut io.Closer
)

// senf_sensing_start starts the sensing on the gNB's ring (header and ring,
// size bytes in all, valid until senf_sensing_stop returns). It returns 0,
// -1 for a configuration or ring it cannot use, -2 when already running.
//
//export senf_sensing_start
func senf_sensing_start(ring unsafe.Pointer, size C.uint64_t, cfgJSON *C.char) C.int {
	mu.Lock()
	defer mu.Unlock()
	if cancel != nil {
		return -2
	}
	var c config
	if err := json.Unmarshal([]byte(C.GoString(cfgJSON)), &c); err != nil {
		os.Stderr.WriteString("senf sensing: configuration: " + err.Error() + "\n")
		return -1
	}
	mem := unsafe.Slice((*byte)(ring), int(size))
	if _, err := sensetap.FromMemory(mem); err != nil {
		os.Stderr.WriteString("senf sensing: ring: " + err.Error() + "\n")
		return -1
	}
	var w io.Writer = os.Stdout
	colour := tossilog.ColourWanted()
	logOut = nil
	if c.LogFile != "" {
		f, err := os.OpenFile(c.LogFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			os.Stderr.WriteString("senf sensing: log file: " + err.Error() + "\n")
			return -1
		}
		w, logOut, colour = f, f, false
	}
	if c.Threads <= 0 {
		c.Threads = 4
	}
	runtime.GOMAXPROCS(c.Threads)
	log := logger.NewTo("GNB", logger.ParseLevel(c.LogLevel), w, colour)
	version, build := tossilog.BuildInfo()
	log.Info("Sensing started inside the gNB", "version", version, "build", build, "gnb_id", c.GNBID, "name", c.Name,
		"senf", c.SenF, "threads", c.Threads)

	ctx, stop := context.WithCancel(context.Background())
	cancel, done = stop, make(chan struct{})
	go func(done chan struct{}) {
		defer close(done)
		if err := monosense.Run(ctx, c.Options, mem, log); err != nil {
			log.Error("Sensing ended", "err", err)
		}
	}(done)
	return 0
}

// senf_sensing_stop stops the sensing (waiting up to 10 s) and closes its
// Ns association; afterwards the gNB may free the ring.
//
//export senf_sensing_stop
func senf_sensing_stop() {
	mu.Lock()
	defer mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		os.Stderr.WriteString("senf sensing: did not stop within 10 s\n")
	}
	if logOut != nil {
		_ = logOut.Close()
	}
	cancel, done, logOut = nil, nil, nil
}

func main() {}
