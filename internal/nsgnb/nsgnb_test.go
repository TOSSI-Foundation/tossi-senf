// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nsgnb

import (
	"context"
	"log/slog"
	"math"
	"math/rand/v2"
	"net"
	"os"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/fusion"
	"github.com/TOSSI-Foundation/tossi-senf/internal/gad"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/nsap"
	"github.com/ishidawataru/sctp"
)

// The tests play the SenF on a raw SCTP endpoint, so that they see every
// PDU the gNB sends (with its stream and ppid) and can send it anything.

var origin = geo.Geodetic{Lat: 52.52, Lon: 13.405, H: 25}

// script is a Sensor that returns the queued results, one per call.
type script chan Result

func (s script) Sense(ctx context.Context) (Result, error) {
	select {
	case r := <-s:
		return r, nil
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
}

type pdu struct {
	m      nsap.Message
	stream uint16
	ppid   uint32
}

type peer struct {
	t    *testing.T
	ln   *sctp.SCTPListener
	conn *sctp.SCTPConn
	in   chan pdu
	port int
}

func newPeer(t *testing.T) *peer {
	t.Helper()
	port := 39300 + rand.IntN(600)
	ip, _ := net.ResolveIPAddr("ip", "127.0.0.1")
	ln, err := sctp.ListenSCTPExt("sctp", &sctp.SCTPAddr{IPAddrs: []net.IPAddr{*ip}, Port: port}, sctp.InitMsg{NumOstreams: 2, MaxInstreams: 2})
	if err != nil {
		t.Skipf("SCTP not available: %v", err)
	}
	p := &peer{t: t, ln: ln, in: make(chan pdu, 64), port: port}
	t.Cleanup(func() { _ = ln.Close() })
	return p
}

// accept waits for the gNB's association (the gNB establishes it).
func (p *peer) accept() {
	p.t.Helper()
	c, err := p.ln.AcceptSCTP()
	if err != nil {
		p.t.Fatal(err)
	}
	if err := c.SubscribeEvents(sctp.SCTP_EVENT_DATA_IO); err != nil {
		p.t.Fatal(err)
	}
	p.conn = c
	p.t.Cleanup(func() { _ = c.Close() })
	in := make(chan pdu, 64)
	p.in = in
	go func() {
		buf := make([]byte, 1<<16)
		for {
			n, info, err := c.SCTPRead(buf)
			if err != nil {
				close(in)
				return
			}
			m, _, err := nsap.Parse(buf[:n])
			if err != nil {
				p.t.Errorf("gNB sent a PDU that does not decode: %v", err)
				continue
			}
			var x pdu
			x.m = m
			if info != nil {
				x.stream, x.ppid = info.Stream, info.PPID>>24|(info.PPID>>8)&0xff00|(info.PPID<<8)&0xff0000|info.PPID<<24
			}
			in <- x
		}
	}()
}

func (p *peer) recv() pdu {
	p.t.Helper()
	select {
	case x, ok := <-p.in:
		if !ok {
			p.t.Fatal("association closed")
		}
		return x
	case <-time.After(5 * time.Second):
		p.t.Fatal("nothing from the gNB")
	}
	return pdu{}
}

func (p *peer) send(m nsap.Message) {
	p.t.Helper()
	b, err := nsap.Encode(m)
	if err != nil {
		p.t.Fatal(err)
	}
	p.sendRaw(b)
}

func (p *peer) sendRaw(b []byte) {
	p.t.Helper()
	if _, err := p.conn.SCTPWrite(b, &sctp.SndRcvInfo{Stream: 0}); err != nil {
		p.t.Fatal(err)
	}
}

// up runs the gNB against the peer and completes Ns Setup.
func up(t *testing.T, cfgf func(*Config)) (*peer, script, context.CancelFunc, nsap.NsSetupRequest, chan struct{}) {
	t.Helper()
	p := newPeer(t)
	s := make(script, 16)
	cfg := Config{
		SenF: "127.0.0.1", Port: p.port, Bind: "127.0.0.1", PPID: 77, PLMN: [3]byte{0x13, 0x00, 0x62}, GNBID: 411, IDBits: 24, Name: "gnb-under-test",
		Supported: nsap.Area{Circle: &nsap.Circle{Reference: gad.EncodePoint(gad.Point{Lat: origin.Lat, Lon: origin.Lon}), Radius: 20},
			Altitude: &nsap.AltitudeRange{Higher: 1000, Lower: -100}},
		TRPs:  []TRP{{At: origin, Bearing: 0.5, PosUncertainty: 1, UnambiguousVr: 50}},
		Retry: 50 * time.Millisecond,
	}
	if cfgf != nil {
		cfgf(&cfg)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	go func() {
		defer close(done)
		_ = Run(ctx, cfg, s, log)
	}()
	t.Cleanup(func() { cancel(); <-done })
	p.accept()
	x := p.recv()
	req, ok := x.m.(nsap.NsSetupRequest)
	if !ok {
		t.Fatalf("first PDU %T, want NS SETUP REQUEST (TS 38.483 8.2.1)", x.m)
	}
	if x.ppid != 77 || x.stream != streamCommon {
		t.Fatalf("setup on stream %d ppid %d", x.stream, x.ppid)
	}
	p.send(nsap.NsSetupResponse{SenFName: nsap.Name{Printable: "senf"}})
	return p, s, cancel, req, done
}

// a circle area of radius m around the point d metres east and n north of
// the origin
func circle(e, n, radius float64) nsap.Area {
	g := geo.NewFrame(origin).ENUToGeodetic(geo.Vec3{e, n, 0})
	return nsap.Area{Circle: &nsap.Circle{Reference: gad.EncodePoint(gad.Point{Lat: g.Lat, Lon: g.Lon}), Radius: int(math.Ceil(radius / 50))},
		Altitude: &nsap.AltitudeRange{Higher: 1000, Lower: -100}}
}

// a point of TRP 0 at east e, north n, up u metres
func point(e, n, u float64) fusion.Point {
	v := geo.Vec3{e, n, u}
	az, zen, r := geo.Angles(v)
	return fusion.Point{TRP: 0, Range: r, Az: az, Zen: zen, Vr: -3, SigR: 0.2, SigVr: 0.1, SigAz: 0.01, SigZen: 0.01, Power: 100}
}

func points(r nsap.Results) int {
	n := 0
	for _, t := range r.TRPs {
		for _, p := range t.Ports {
			n += len(p.Points)
		}
	}
	return n
}

func TestSetup(t *testing.T) {
	_, _, _, req, _ := up(t, nil)
	if req.GNB.PLMN != [3]byte{0x13, 0x00, 0x62} || req.GNB.ID != 411 || req.GNB.Bits != 24 {
		t.Fatalf("gNB %+v", req.GNB)
	}
	if req.Name == nil || req.Name.String() != "gnb-under-test" {
		t.Fatalf("name %v", req.Name)
	}
	if len(req.Areas) != 1 || req.Areas[0].Circle == nil || req.Areas[0].Circle.Radius != 20 {
		t.Fatalf("areas %+v", req.Areas)
	}
	if len(req.TRPs) != 1 || req.TRPs[0].HA == nil || gad.HAUncertainty(req.TRPs[0].HA.SemiMajor) < 0.9 ||
		req.TRPs[0].LCS.Bearing != int(math.Round(0.5/math.Pi*1800)) || req.TRPs[0].UnambiguousVr != 5000 {
		t.Fatalf("TRP %+v %+v", req.TRPs[0], *req.TRPs[0].HA)
	}
}

func TestOneTime(t *testing.T) {
	p, s, _, _, _ := up(t, nil)
	p.send(nsap.SensingRequest{MeasurementID: 1, Mode: nsap.ReportingMode{Kind: nsap.ReportOneTime}, Area: circle(0, 300, 200), Type: nsap.MeasurePoints})
	ts := nsap.TimeStamp{SFN: 517, SCS: 1, Slot: 13}
	s <- Result{Points: []fusion.Point{point(10, 300, 80), point(500, -400, 50)}, Time: ts}
	x := p.recv()
	r, ok := x.m.(nsap.SensingResponse)
	if !ok || r.MeasurementID != 1 || r.Results == nil {
		t.Fatalf("%T %+v, want SENSING RESPONSE with the result (TS 38.483 8.3.3)", x.m, x.m)
	}
	// the point outside the target area is not reported
	if points(*r.Results) != 1 || r.Results.TRPs[0].Time.SFN != 517 || r.Results.TRPs[0].Time.Slot != 13 {
		t.Fatalf("results %+v", *r.Results)
	}
}

func TestPeriodic(t *testing.T) {
	p, s, _, _, _ := up(t, nil)
	p.send(nsap.SensingRequest{MeasurementID: 2, Mode: nsap.ReportingMode{Kind: nsap.ReportPeriodic, Interval: 0}, Area: circle(0, 300, 400), Type: nsap.MeasurePoints})
	x := p.recv()
	if r, ok := x.m.(nsap.SensingResponse); !ok || r.Results != nil {
		t.Fatalf("%T %+v, want SENSING RESPONSE without results", x.m, x.m)
	}
	for i := range 3 {
		s <- Result{Points: []fusion.Point{point(0, 300, 50)}, Time: nsap.TimeStamp{SFN: i, SCS: 1}}
		x = p.recv()
		r, ok := x.m.(nsap.SensingReport)
		if !ok || r.MeasurementID != 2 || points(r.Results) != 1 || r.Results.TRPs[0].Time.SFN != i {
			t.Fatalf("report %d: %T %+v", i, x.m, x.m)
		}
		if x.stream != streamReport {
			t.Fatalf("report on stream %d, want the reporting stream (TS 38.482 7)", x.stream)
		}
	}
	// no new result: no report (a measurement is never reported twice)
	select {
	case x := <-p.in:
		t.Fatalf("unexpected %T", x.m)
	case <-time.After(400 * time.Millisecond):
	}
	p.send(nsap.SensingAbort{MeasurementID: 2})
	time.Sleep(200 * time.Millisecond) // the abort is on its way
	s <- Result{Points: []fusion.Point{point(0, 300, 50)}}
	select {
	case x := <-p.in:
		t.Fatalf("after SENSING ABORT: %T", x.m)
	case <-time.After(400 * time.Millisecond):
	}
}

func TestRequestRefused(t *testing.T) {
	p, _, _, _, _ := up(t, nil)
	for _, tc := range []struct {
		req   nsap.SensingRequest
		cause nsap.Cause
	}{
		{nsap.SensingRequest{MeasurementID: 3, Mode: nsap.ReportingMode{Kind: nsap.ReportOneTime}, Area: circle(0, 5000, 200), Type: nsap.MeasurePoints},
			nsap.Cause{Group: nsap.CauseRadioNetwork, Value: nsap.RadioRequestedAreaNotSupported}},
		{nsap.SensingRequest{MeasurementID: 4, Mode: nsap.ReportingMode{Kind: nsap.ReportOneTime}, Area: circle(0, 300, 200), Type: nsap.MeasureObjects},
			nsap.Cause{Group: nsap.CauseRadioNetwork, Value: nsap.RadioMeasurementTypeNotSupported}},
	} {
		p.send(tc.req)
		x := p.recv()
		f, ok := x.m.(nsap.SensingFailure)
		if !ok || f.MeasurementID != tc.req.MeasurementID || f.Cause != tc.cause {
			t.Fatalf("%T %+v, want SENSING FAILURE %+v (TS 38.483 8.3.3)", x.m, x.m, tc.cause)
		}
	}
	// a measurement ID in use
	p.send(nsap.SensingRequest{MeasurementID: 5, Mode: nsap.ReportingMode{Kind: nsap.ReportPeriodic}, Area: circle(0, 300, 200), Type: nsap.MeasurePoints})
	if _, ok := p.recv().m.(nsap.SensingResponse); !ok {
		t.Fatal("first request refused")
	}
	p.send(nsap.SensingRequest{MeasurementID: 5, Mode: nsap.ReportingMode{Kind: nsap.ReportPeriodic}, Area: circle(0, 300, 200), Type: nsap.MeasurePoints})
	if _, ok := p.recv().m.(nsap.SensingFailure); !ok {
		t.Fatal("measurement ID in use accepted")
	}
}

func TestModification(t *testing.T) {
	p, s, _, _, _ := up(t, nil)
	p.send(nsap.SensingModificationRequest{MeasurementID: 9})
	if f, ok := p.recv().m.(nsap.SensingModificationFailure); !ok || f.Cause.Value != nsap.RadioUnknownMeasurementID {
		t.Fatal("modification of an unknown measurement accepted")
	}
	p.send(nsap.SensingRequest{MeasurementID: 6, Mode: nsap.ReportingMode{Kind: nsap.ReportPeriodic}, Area: circle(0, 300, 400), Type: nsap.MeasurePoints})
	p.recv()
	far := circle(0, 9000, 200)
	p.send(nsap.SensingModificationRequest{MeasurementID: 6, Area: &far})
	if f, ok := p.recv().m.(nsap.SensingModificationFailure); !ok || f.Cause.Value != nsap.RadioRequestedAreaNotSupported {
		t.Fatal("unsupported area accepted")
	}
	// the gNB applies the new target area (TS 38.483 8.3.4)
	west := circle(-400, 0, 200)
	p.send(nsap.SensingModificationRequest{MeasurementID: 6, Area: &west})
	if _, ok := p.recv().m.(nsap.SensingModificationResponse); !ok {
		t.Fatal("modification refused")
	}
	s <- Result{Points: []fusion.Point{point(0, 300, 50), point(-400, 10, 50)}}
	r, ok := p.recv().m.(nsap.SensingReport)
	if !ok || points(r.Results) != 1 {
		t.Fatalf("report after the modification: %+v", r)
	}
	pt := r.Results.TRPs[0].Ports[0].Points[0]
	if az := float64(pt.Azimuth) / 10; math.Abs(az-90) > 2 { // west: 90 degrees counter clockwise from North
		t.Fatalf("reported azimuth %.1f, want the western point", az)
	}
}

func TestEventTriggered(t *testing.T) {
	p, s, _, _, _ := up(t, nil)
	p.send(nsap.SensingRequest{MeasurementID: 7, Mode: nsap.ReportingMode{Kind: nsap.ReportEventTriggered, Triggers: []int{0, 1}},
		Area: circle(0, 300, 400), Type: nsap.MeasurePoints})
	p.recv()
	in := []fusion.Point{point(0, 300, 50)}
	for i, pts := range [][]fusion.Point{nil, in, in, nil, nil, in} {
		s <- Result{Points: pts, Time: nsap.TimeStamp{SFN: i}}
	}
	// reports when an object appears (SFN 1), is lost (3) and appears again (5)
	for _, want := range []int{1, 3, 5} {
		r, ok := p.recv().m.(nsap.SensingReport)
		if !ok || r.Results.TRPs[0].Time.SFN != want {
			t.Fatalf("report %+v, want the one of SFN %d", r, want)
		}
	}
}

func TestErrorIndication(t *testing.T) {
	p, _, _, _, _ := up(t, nil)
	p.sendRaw([]byte{0xde, 0xad, 0xbe, 0xef})
	x := p.recv()
	e, ok := x.m.(nsap.ErrorIndication)
	if !ok || e.Cause == nil || e.Cause.Group != nsap.CauseProtocol {
		t.Fatalf("%T %+v, want ERROR INDICATION (TS 38.483 8.2.3)", x.m, x.m)
	}
}

func TestBeforeSetupAndTimeToWait(t *testing.T) {
	p := newPeer(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	cfg := Config{SenF: "127.0.0.1", Port: p.port, Bind: "127.0.0.1", GNBID: 1, Name: "g",
		Supported: circle(0, 0, 1000), TRPs: []TRP{{At: origin}}, Retry: 10 * time.Millisecond}
	go func() {
		defer close(done)
		_ = Run(ctx, cfg, make(script), log)
	}()
	defer func() { cancel(); <-done }()
	p.accept()
	if _, ok := p.recv().m.(nsap.NsSetupRequest); !ok {
		t.Fatal("no setup")
	}
	// before the setup completes a sensing request is out of state
	p.send(nsap.SensingRequest{MeasurementID: 1, Area: circle(0, 0, 100), Type: nsap.MeasurePoints})
	if e, ok := p.recv().m.(nsap.ErrorIndication); !ok || e.Cause.Value != nsap.ProtoMessageNotCompatibleWithState {
		t.Fatal("request before the setup not refused")
	}
	p.send(nsap.NsSetupFailure{Cause: nsap.Cause{Group: nsap.CauseMisc}, TimeToWait: 0}) // 1 s
	refused := time.Now()
	p.accept()
	if _, ok := p.recv().m.(nsap.NsSetupRequest); !ok {
		t.Fatal("no new setup")
	}
	if d := time.Since(refused); d < time.Second {
		t.Fatalf("set up again after %v, the Time to Wait is 1 s (TS 38.483 8.2.1)", d)
	}
}

func TestFailureIndicationOnStop(t *testing.T) {
	p, _, cancel, _, done := up(t, nil)
	p.send(nsap.SensingRequest{MeasurementID: 8, Mode: nsap.ReportingMode{Kind: nsap.ReportPeriodic}, Area: circle(0, 300, 400), Type: nsap.MeasurePoints})
	p.recv()
	cancel()
	<-done
	x := p.recv()
	f, ok := x.m.(nsap.SensingFailureIndication)
	if !ok || f.MeasurementID != 8 || f.Cause.Value != nsap.RadioMeasurementStoppedByGNB {
		t.Fatalf("%T %+v, want SENSING FAILURE INDICATION (TS 38.483 8.3.2)", x.m, x.m)
	}
}

func TestFailureIndicationNoResults(t *testing.T) {
	p, _, _, _, _ := up(t, func(c *Config) { c.FailAfter = 1500 * time.Millisecond })
	p.send(nsap.SensingRequest{MeasurementID: 10, Mode: nsap.ReportingMode{Kind: nsap.ReportPeriodic}, Area: circle(0, 300, 400), Type: nsap.MeasurePoints})
	p.recv()
	x := p.recv() // the sensor never answers
	if f, ok := x.m.(nsap.SensingFailureIndication); !ok || f.MeasurementID != 10 {
		t.Fatalf("%T, want SENSING FAILURE INDICATION", x.m)
	}
}

func TestDSCP(t *testing.T) {
	p := newPeer(t)
	go p.accept()
	ip, _ := net.ResolveIPAddr("ip", "127.0.0.1")
	c, err := sctp.DialSCTP("sctp", &sctp.SCTPAddr{IPAddrs: []net.IPAddr{*ip}}, &sctp.SCTPAddr{IPAddrs: []net.IPAddr{*ip}, Port: p.port})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := setDSCP(c, 46); err != nil {
		t.Fatal(err)
	}
	rc, _ := c.SyscallConn()
	var tos int
	_ = rc.Control(func(fd uintptr) { tos, _ = syscall.GetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_TOS) })
	// the DSCP is the upper 6 bits; the kernel may set the ECN bits below
	if tos>>2 != 46 {
		t.Fatalf("TOS %#x: DSCP %d, want EF (46)", tos, tos>>2)
	}
}

// counting is a Sensor that answers at once and counts its calls.
type counting struct{ n atomic.Int64 }

func (c *counting) Sense(ctx context.Context) (Result, error) {
	c.n.Add(1)
	return Result{Points: []fusion.Point{point(0, 300, 50)}}, nil
}

// A periodic measurement makes the gNB sense once per report, not all the
// time (the sensing shares the gNB's CPUs).
func TestSensingOnDemand(t *testing.T) {
	p := newPeer(t)
	c := &counting{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	go func() {
		defer close(done)
		_ = Run(ctx, Config{SenF: "127.0.0.1", Port: p.port, Bind: "127.0.0.1", GNBID: 1, Name: "g",
			Supported: circle(0, 0, 1000), TRPs: []TRP{{At: origin}}}, c, log)
	}()
	defer func() { cancel(); <-done }()
	p.accept()
	p.recv()
	p.send(nsap.NsSetupResponse{SenFName: nsap.Name{Printable: "senf"}})
	time.Sleep(200 * time.Millisecond)
	if n := c.n.Load(); n != 0 {
		t.Fatalf("%d sensing calls without a measurement", n)
	}
	p.send(nsap.SensingRequest{MeasurementID: 1, Mode: nsap.ReportingMode{Kind: nsap.ReportPeriodic, Interval: 0}, Area: circle(0, 300, 400), Type: nsap.MeasurePoints})
	p.recv()
	reports := 0
	for end := time.Now().Add(time.Second); time.Now().Before(end); {
		if _, ok := p.recv().m.(nsap.SensingReport); ok {
			reports++
		}
	}
	if n := c.n.Load(); n > int64(reports)+2 {
		t.Fatalf("%d sensing calls for %d reports", n, reports)
	}
	t.Logf("%d sensing calls for %d reports", c.n.Load(), reports)
}

// panicking is a Sensor that panics, as a bug in the sensing would.
type panicking struct{}

func (panicking) Sense(context.Context) (Result, error) { panic("sensing bug") }

// A panic in the sensing does not stop the gNB: the measurement ends with
// SENSING FAILURE INDICATION and Ns stays up.
func TestSensorPanic(t *testing.T) {
	p := newPeer(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError + 4}))
	go func() {
		defer close(done)
		_ = Run(ctx, Config{SenF: "127.0.0.1", Port: p.port, Bind: "127.0.0.1", GNBID: 1, Name: "g", FailAfter: time.Second,
			Supported: circle(0, 0, 1000), TRPs: []TRP{{At: origin}}}, panicking{}, log)
	}()
	defer func() { cancel(); <-done }()
	p.accept()
	p.recv()
	p.send(nsap.NsSetupResponse{SenFName: nsap.Name{Printable: "senf"}})
	p.send(nsap.SensingRequest{MeasurementID: 3, Mode: nsap.ReportingMode{Kind: nsap.ReportPeriodic}, Area: circle(0, 300, 400), Type: nsap.MeasurePoints})
	p.recv()
	if f, ok := p.recv().m.(nsap.SensingFailureIndication); !ok || f.MeasurementID != 3 {
		t.Fatal("no SENSING FAILURE INDICATION after the sensor failed")
	}
	// Ns is still up: a new request is answered
	p.send(nsap.SensingRequest{MeasurementID: 4, Mode: nsap.ReportingMode{Kind: nsap.ReportPeriodic}, Area: circle(0, 300, 400), Type: nsap.MeasurePoints})
	if _, ok := p.recv().m.(nsap.SensingResponse); !ok {
		t.Fatal("Ns not serving after the sensor failed")
	}
}
