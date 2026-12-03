// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nrf

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/config"
)

func TestRegisterHeartbeatDeregister(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	var profile map[string]any
	nrfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, r.Method+" "+r.URL.Path+" "+r.Header.Get("Content-Type"))
		switch r.Method {
		case http.MethodPut:
			raw, err := io.ReadAll(r.Body)
			if err == nil {
				err = json.Unmarshal(raw, &profile)
			}
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			if _, err := w.Write([]byte(`{"heartBeatTimer":1}`)); err != nil {
				t.Error(err)
			}
		case http.MethodPatch:
			w.WriteHeader(http.StatusNoContent)
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer nrfSrv.Close()
	c, err := config.Parse([]byte("nfInstanceId: 9b2b6a3e-5c1d-4f7e-8a2b-3c4d5e6f7a80\nsbi: {registerAddress: 10.1.2.3, port: 8000}\n" +
		"nrf: {register: true, uri: " + nrfSrv.URL + ", heartbeatSeconds: 10, plmnList: [{mcc: '001', mnc: '01'}]}\nsource: {type: sim, sim: {}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		cl, err := New(c, http.DefaultClient, slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err != nil {
			t.Error(err)
			return
		}
		cl.Run(ctx)
	}()
	time.Sleep(1500 * time.Millisecond) // the NRF granted a 1 s heartbeat
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	base := "/nnrf-nfm/v1/nf-instances/9b2b6a3e-5c1d-4f7e-8a2b-3c4d5e6f7a80"
	if len(calls) < 3 || calls[0] != "PUT "+base+" application/json" ||
		calls[1] != "PATCH "+base+" application/json-patch+json" || calls[len(calls)-1] != "DELETE "+base+" " {
		t.Fatalf("calls %v", calls)
	}
	if profile["nfType"] != "SENF" || profile["nfStatus"] != "REGISTERED" {
		t.Fatalf("profile %v", profile)
	}
	svc := profile["nfServices"].([]any)[0].(map[string]any)
	if svc["serviceName"] != "nsenf-sensing" || svc["versions"].([]any)[0].(map[string]any)["apiVersionInUri"] != "v1" {
		t.Fatalf("service %v", svc)
	}
	if pl, ok := profile["plmnList"].([]any); !ok || pl[0].(map[string]any)["mnc"] != "01" {
		t.Fatalf("plmnList %v", profile["plmnList"])
	}
	if _, ok := profile["senfInfo"]; !ok {
		t.Fatal("no senfInfo")
	}
}
