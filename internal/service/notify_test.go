// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/models"
)

// abort drops what is queued, cancels the POST in flight and returns
// promptly; the failure callback is not called.
func TestNotifierAbort(t *testing.T) {
	var got atomic.Int32
	release := make(chan struct{})
	af := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			return
		}
		got.Add(1)
		select { // a slow AF: hold the first answer
		case <-release:
		case <-r.Context().Done():
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer af.Close()
	defer close(release)
	var failed atomic.Bool
	n := newNotifier(af.Client(), slog.New(slog.DiscardHandler), func() string { return af.URL }, func(error) { failed.Store(true) })
	for i := 0; i < 3; i++ {
		n.send(models.SensingServiceNotification{NotifCorreID: "c"})
	}
	deadline := time.Now().Add(time.Second)
	for got.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	start := time.Now()
	n.abort()
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("abort took %v", d)
	}
	time.Sleep(100 * time.Millisecond)
	if g := got.Load(); g != 1 {
		t.Fatalf("%d notifications reached the AF, want only the one in flight", g)
	}
	if failed.Load() {
		t.Fatal("failure callback after abort")
	}
}
