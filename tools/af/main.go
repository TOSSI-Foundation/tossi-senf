// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Command af is a test Application Function for the SenF: it subscribes to
// Nsenf_SensingService (TS 29.545), receives the notifications on an HTTP/2
// cleartext endpoint and prints them, and unsubscribes on Ctrl-C. With -nef
// it is an untrusted AF instead and uses the NEF SensingService API
// (TS 29.522 clause 5.49) at that apiRoot.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/models"
	"github.com/TOSSI-Foundation/tossi-senf/internal/sbi"
)

func main() {
	senf := flag.String("senf", "http://127.0.0.1:8000", "SenF apiRoot")
	listen := flag.String("listen", "127.0.0.1:9000", "notification listener")
	afID := flag.String("af", "utm-1", "AF identifier")
	lat := flag.Float64("lat", 48.1, "target area centre latitude")
	lon := flag.Float64("lon", 11.6, "target area centre longitude")
	radius := flag.Float64("radius", 600, "target area radius, m")
	mode := flag.String("mode", "PERIODIC", "PERIODIC, ONE_TIME or EVENT_TRIGGER")
	interval := flag.Int("interval", 2, "repInterval, s")
	maxRep := flag.Int("max", 0, "maxRepNum (0: none)")
	event := flag.String("event", "OBJECT_ENTERING_AREA", "event type for EVENT_TRIGGER")
	cacert := flag.String("cacert", "", "CA certificate for https apiRoots (the core CA)")
	sni := flag.String("sni", "", "TLS server name to verify (the certificate's name when the apiRoot is an IP address)")
	threshold := flag.Int("threshold", 2, "numObjThrUp for AERIAL_OBJECT_COUNT_EXCEEDED")
	save := flag.String("save", "", "file for the received notifications (JSON lines)")
	nef := flag.String("nef", "", "NEF apiRoot: use 3gpp-sensing (TS 29.522) instead of Nsenf")
	deleteAfter := flag.Duration("delete-after", 0, "unsubscribe (DELETE) after this time, sent to the Location path on the -senf / -nef address (for a Location host this host cannot resolve)")
	afArea := flag.String("note", "", "free text printed with the result (test case name)")
	flag.Parse()
	var saved *json.Encoder
	if *save != "" {
		f, err := os.Create(*save)
		if err != nil {
			log.Fatal(err)
		}
		defer f.Close()
		saved = json.NewEncoder(f)
	}

	done := make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var n models.SensingServiceNotification
		raw, err := io.ReadAll(r.Body)
		if err == nil {
			if *nef != "" {
				n, err = fromNEF(raw)
			} else {
				err = json.Unmarshal(raw, &n)
			}
		}
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		show(n, r.Proto)
		if saved != nil {
			if err := saved.Encode(n); err != nil {
				log.Print(err)
			}
		}
		if n.TerminationInd {
			close(done)
		}
	})
	p := new(http.Protocols)
	p.SetHTTP1(true)
	p.SetUnencryptedHTTP2(true)
	ctx := context.Background()
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	go func() {
		if serr := (&http.Server{Handler: h, Protocols: p, ReadHeaderTimeout: 5 * time.Second}).Serve(ln); serr != nil {
			log.Print(serr)
		}
	}()

	r := *radius
	sub := models.SensingServiceSubscription{
		AfID: *afID, NotifURI: "http://" + ln.Addr().String() + "/notify", NotifCorreID: fmt.Sprintf("af-%d", os.Getpid()),
		SensReq: &models.SensingServiceRequirements{SensingType: models.ObjectTracking, TargetSensingArea: []models.TargetSensingArea{{
			TargetArea: models.GeographicArea{Shape: models.ShapePointUncertaintyCircle, Point: &models.GeographicalCoordinates{Lat: *lat, Lon: *lon}, Uncertainty: &r},
			AltInfo:    &models.SensingAltitudeRange{MaxAltitude: 500},
		}}},
		SensRepParams: &models.SensingReportingParams{RepMode: models.NotificationMethod(*mode)},
	}
	switch *mode {
	case "PERIODIC":
		sub.SensRepParams.RepInterval = interval
	case "EVENT_TRIGGER":
		cond := models.SensingEventCondition{EventType: models.SensingEvent(*event)}
		if cond.EventType == models.EventObjectCountExceeded {
			cond.EventInfo = &models.SensingEventInformation{NumObjThrUp: threshold}
		}
		sub.SensRepParams.EventCondList = []models.SensingEventCondition{cond}
	}
	if *maxRep > 0 {
		sub.SensRepParams.MaxRepNum = maxRep
	}
	target := *senf + "/nsenf-sensing/v1/subscriptions"
	var body []byte
	if *nef != "" {
		target = *nef + "/3gpp-sensing/v1/" + *afID + "/subscriptions"
		body, err = json.Marshal(toNEF(sub, *interval))
	} else {
		body, err = json.Marshal(sub)
	}
	if err != nil {
		log.Fatal(err)
	}
	tlsCfg, err := sbi.ClientTLS(*cacert)
	if err != nil {
		log.Fatal(err)
	}
	tlsCfg.ServerName = *sni
	cli := sbi.NewClient(tlsCfg)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		log.Fatal(err)
	}
	req.Header.Set("Content-Type", sbi.ContentJSON)
	resp, err := cli.Do(req)
	if err != nil {
		log.Fatal(err)
	}
	raw, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("POST subscriptions -> %d %s (%s)\n", resp.StatusCode, resp.Header.Get("Location"), resp.Proto)
	if resp.StatusCode != http.StatusCreated {
		fmt.Println(string(raw))
		os.Exit(1)
	}
	loc := resp.Header.Get("Location")
	if *afArea != "" {
		fmt.Println("case:", *afArea)
	}
	if *deleteAfter > 0 {
		base := *senf
		if *nef != "" {
			base = *nef
		}
		if u, perr := url.Parse(loc); perr == nil {
			loc = base + u.Path
		}
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	var after <-chan time.Time
	if *deleteAfter > 0 {
		after = time.After(*deleteAfter)
	}
	unsubscribe := func() {
		dctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(dctx, http.MethodDelete, loc, nil)
		if err != nil {
			log.Fatal(err)
		}
		if resp, err := cli.Do(req); err == nil {
			fmt.Printf("DELETE -> %d\n", resp.StatusCode)
			resp.Body.Close()
		} else {
			fmt.Printf("DELETE failed: %v\n", err)
		}
	}
	select {
	case <-after:
		unsubscribe()
	case <-sig:
		unsubscribe()
	case <-done:
		fmt.Println("subscription ended by the SenF")
	}
}

func show(n models.SensingServiceNotification, proto string) {
	var b strings.Builder
	fmt.Fprintf(&b, "%s notification (%s) corr=%s", time.Now().Format("15:04:05.000"), proto, n.NotifCorreID)
	if n.TerminationInd {
		fmt.Fprintf(&b, " TERMINATED cause=%q", n.Cause)
	}
	if r := n.SensingReport; r != nil {
		fmt.Fprintf(&b, " report=%s objects=%d", r.ReportIdentifier, len(r.SensingResults))
		for _, x := range r.SensingResults {
			l := x.LocInfo
			fmt.Fprintf(&b, "\n   %s  lat %.6f lon %.6f alt %6.1f m  +-%.1f/%.1f m (%d%%)  %5.1f km/h @%03d deg  vert %4.1f km/h %s",
				x.ObjID[:8], l.Point.Lat, l.Point.Lon, *l.Altitude, l.UncertaintyEllipse.SemiMajor, *l.UncertaintyAltitude,
				*l.Confidence, x.Velocity.HSpeed, x.Velocity.Bearing, *x.Velocity.VSpeed, x.Velocity.VDirection)
		}
	}
	fmt.Println(b.String())
}
