// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package nsgnb is the gNB end of the Ns interface for a gNB acting as a
// Sensing Entity (TS 23.137 4.1, TS 38.480 to 38.483 V0.1.0): it
// establishes the SCTP association to the SenF (TS 38.482 clause 7, "the
// gNB shall establish the SCTP association"), runs Ns Setup, and serves the
// SenF's sensing procedures with the Level C points of a Sensor
// (TR 38.765 7.4). The procedure behaviour follows TS 38.483 clause 8; the
// message coding is the provisional TOSSI-NsAP-Draft (internal/nsap), as
// TS 38.483 V0.1.0 has no ASN.1 yet.
package nsgnb

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"sync"
	"syscall"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/area"
	"github.com/TOSSI-Foundation/tossi-senf/internal/fusion"
	"github.com/TOSSI-Foundation/tossi-senf/internal/gad"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/ns"
	"github.com/TOSSI-Foundation/tossi-senf/internal/nsap"
	"github.com/TOSSI-Foundation/tossi-senf/internal/nssource"
	"github.com/ishidawataru/sctp"
)

// Streams (TS 38.482 clause 7): one stream for the procedures other than
// measurement reporting, one reserved for measurement reporting; a
// measurement keeps its stream while it runs.
const (
	streamCommon = 0
	streamReport = 1
	nofStreams   = 2
)

// TRP is a TRP of the gNB that senses.
type TRP struct {
	At      geo.Geodetic
	Bearing float64 // boresight, rad counter clockwise from North
	// PosUncertainty is the 68 % horizontal and vertical uncertainty of
	// At, m (TRP location assistance information, TR 38.765 5.3).
	PosUncertainty float64
	// UnambiguousVr is the largest unambiguous radial velocity, m/s.
	UnambiguousVr float64
}

// Config is the gNB's Ns configuration (from the gNB's own configuration;
// the SenF address is configured, TS 23.137 5.2.2 and TR 38.765 7 define no
// discovery of the SenF by the gNB).
type Config struct {
	SenF string // SenF Ns address
	Port int    // SCTP destination port (TS 38.482: to be assigned by CT4)
	Bind string // local address, empty: any
	PPID uint32 // SCTP ppid of NsAP (TS 38.482: to be assigned by IANA)
	// DSCP marks the association's packets (TS 38.482 6: the gNB shall
	// support Diffserv code point marking), 0: unmarked.
	DSCP int
	// The gNB's identity: same PLMN as the SenF (TS 23.137 4.1).
	PLMN   [3]byte // BCD as in TS 38.413 PLMN Identity
	GNBID  uint32
	IDBits int // 22..32
	Name   string
	// Supported is the gNB's supported sensing area (Ns Setup).
	Supported nsap.Area
	TRPs      []TRP
	// Retry is the pause before connecting again after the association
	// fails or the SenF refuses the setup without a Time to Wait.
	Retry time.Duration
	// FailAfter: when a measurement runs and the sensor gives no result
	// for this long, the gNB ends its measurements with SENSING FAILURE
	// INDICATION (default 30 s).
	FailAfter time.Duration
}

// Result is one sensing result of the gNB: the Level C points of its TRPs
// (fusion.Point.TRP indexes Config.TRPs) and the time stamp of the
// measurement (SFN and slot of the gNB, TS 38.483 9.2.1.17).
type Result struct {
	Points []fusion.Point
	Time   nsap.TimeStamp
}

// Sensor senses: Sense returns the result of the newest CPI that completed
// after the previous call, blocking until there is one or ctx ends.
type Sensor interface {
	Sense(ctx context.Context) (Result, error)
}

// Run serves Ns until ctx ends, connecting again after failures. On the way
// out it ends the running measurements with SENSING FAILURE INDICATION.
func Run(ctx context.Context, cfg Config, s Sensor, log *slog.Logger) error {
	if cfg.Retry <= 0 {
		cfg.Retry = 5 * time.Second
	}
	if cfg.FailAfter <= 0 {
		cfg.FailAfter = 30 * time.Second
	}
	if cfg.IDBits < 22 || cfg.IDBits > 32 {
		cfg.IDBits = 22
	}
	frame := geo.NewFrame(cfg.TRPs[0].At)
	sup, err := nssource.AreaFromNsAP(cfg.Supported, frame)
	if err != nil {
		return fmt.Errorf("nsgnb: supported area: %w", err)
	}
	h := newHub(s, log.With("part", "sensing"))
	log = log.With("part", "ns")
	for ctx.Err() == nil {
		g := &gnb{cfg: cfg, log: log, frame: frame, supported: sup, hub: h, meas: map[int]*measurement{}}
		wait, err := g.run(ctx)
		if ctx.Err() != nil {
			break
		}
		wait = max(wait, cfg.Retry)
		log.Warn("Ns association ended, connecting again", "err", err, "in", wait)
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
	h.drain()
	return nil
}

// gnb is one SCTP association's life.
type gnb struct {
	cfg       Config
	log       *slog.Logger
	frame     geo.Frame // ENU frame at the first TRP
	supported area.Area
	hub       *hub
	conn      *sctp.SCTPConn
	wmu       sync.Mutex
	mu        sync.Mutex
	setupDone bool
	meas      map[int]*measurement
}

func (g *gnb) id() nsap.GlobalGNBID {
	return nsap.GlobalGNBID{PLMN: g.cfg.PLMN, ID: g.cfg.GNBID, Bits: g.cfg.IDBits}
}

// run connects, sets up and serves until the association ends. It returns
// the Time to Wait of an NS SETUP FAILURE (TS 38.483 8.2.1).
func (g *gnb) run(ctx context.Context) (time.Duration, error) {
	conn, err := ns.Dial(g.cfg.SenF, g.cfg.Port, nofStreams, g.cfg.Bind)
	if err != nil {
		return 0, err
	}
	g.conn = conn
	if g.cfg.DSCP > 0 {
		if err := setDSCP(conn, g.cfg.DSCP); err != nil {
			g.log.Warn("DSCP not set", "err", err)
		}
	}
	inner, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		<-inner.Done()
		if ctx.Err() != nil {
			// the gNB stops sensing: tell the SenF (TS 38.483 8.3.2)
			g.endAll(nsap.Cause{Group: nsap.CauseRadioNetwork, Value: nsap.RadioMeasurementStoppedByGNB})
		}
		_ = conn.Close()
	}()
	// a measurement whose sensor has stopped giving results is ended by
	// the gNB (TS 38.483 8.3.2)
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-inner.Done():
				return
			case <-t.C:
				if g.hub.stale() > g.cfg.FailAfter {
					g.log.Warn("no sensing result", "for", g.hub.stale().Round(time.Second))
					g.endAll(nsap.Cause{Group: nsap.CauseRadioNetwork, Value: nsap.RadioMeasurementStoppedByGNB})
				}
			}
		}
	}()
	// Ns Setup is the first NsAP procedure (TS 38.483 8.2.1)
	if err := g.send(g.setupRequest(), streamCommon); err != nil {
		return 0, err
	}
	buf := make([]byte, 1<<16)
	for {
		n, _, err := conn.SCTPRead(buf)
		if err != nil {
			g.stopAll()
			if errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
				return 0, nil
			}
			return 0, err
		}
		if wait, done := g.handle(inner, buf[:n]); done {
			g.stopAll()
			return wait, errors.New("nsgnb: Ns setup refused")
		}
	}
}

func (g *gnb) send(m nsap.Message, stream uint16) error {
	b, err := nsap.Encode(m)
	if err != nil {
		return err
	}
	g.wmu.Lock()
	defer g.wmu.Unlock()
	p := g.cfg.PPID
	// the ppid is big endian on the wire (TS 38.482 7)
	_, err = g.conn.SCTPWrite(b, &sctp.SndRcvInfo{Stream: stream, PPID: p>>24 | (p>>8)&0xff00 | (p<<8)&0xff0000 | p<<24})
	return err
}

func (g *gnb) sendOrLog(m nsap.Message, stream uint16) {
	if err := g.send(m, stream); err != nil {
		g.log.Warn("send failed", "msg", fmt.Sprintf("%T", m), "err", err)
	}
}

func (g *gnb) setupRequest() nsap.NsSetupRequest {
	name := nsap.Name{Printable: g.cfg.Name}
	req := nsap.NsSetupRequest{GNB: g.id(), Name: &name, Areas: []nsap.Area{g.cfg.Supported}}
	for i, t := range g.cfg.TRPs {
		unc := 0
		if t.PosUncertainty > 0 {
			unc = gad.HAUncertaintyCode(t.PosUncertainty)
		}
		req.TRPs = append(req.TRPs, nsap.TRPInfo{
			ID: i + 1,
			// the high accuracy position of TS 38.455 9.2.49 at 68 %
			HA: &nsap.HAPosition{
				Lat: gad.HALatCode(t.At.Lat), Lon: gad.HALonCode(t.At.Lon), Alt: gad.HAAltCode(t.At.H),
				SemiMajor: unc, SemiMinor: unc, UncAlt: unc, HConf: 68, VConf: 68,
			},
			LCS:           &nsap.LCS{Bearing: int(math.Round(math.Mod(t.Bearing*180/math.Pi+360, 360)*10)) % 3600},
			UnambiguousVr: max(1, int(math.Round(t.UnambiguousVr*100))),
		})
	}
	return req
}

func protocolCause(v int) *nsap.Cause { return &nsap.Cause{Group: nsap.CauseProtocol, Value: v} }

// handle serves one received PDU; done with the Time to Wait when the SenF
// refused the setup.
func (g *gnb) handle(ctx context.Context, raw []byte) (time.Duration, bool) {
	m, p, err := nsap.Parse(raw)
	if err != nil {
		// TS 38.483 8.2.3: an error in an incoming message that cannot
		// be answered with a failure message gets an ERROR INDICATION
		g.log.Warn("PDU not understood", "err", err)
		ei := nsap.ErrorIndication{Cause: protocolCause(nsap.ProtoTransferSyntaxError)}
		if p != nil {
			ei.Cause = protocolCause(nsap.ProtoAbstractSyntaxErrorReject)
			var ie *nsap.IEError
			if errors.As(err, &ie) {
				code, trig := p.ProcedureCode, int(p.Type)
				ei.Diag = &nsap.CriticalityDiagnostics{ProcedureCode: &code, Triggering: &trig,
					IEs: []nsap.IEDiagnostic{{Criticality: ie.Criticality, ID: ie.ID, Missing: ie.Missing}}}
			}
		}
		g.sendOrLog(ei, streamCommon)
		return 0, false
	}
	g.mu.Lock()
	setup := g.setupDone
	g.mu.Unlock()
	switch x := m.(type) {
	case nsap.NsSetupResponse:
		g.mu.Lock()
		g.setupDone = true
		g.mu.Unlock()
		g.log.Info("Ns set up", "gnb", g.cfg.GNBID, "senf", x.SenFName.String())
		return 0, false
	case nsap.NsSetupFailure:
		var wait time.Duration
		if x.TimeToWait >= 0 && x.TimeToWait < len(nsap.TimeToWaitSeconds) {
			// "the gNB shall wait at least for the indicated time" (8.2.1)
			wait = time.Duration(nsap.TimeToWaitSeconds[x.TimeToWait]) * time.Second
		}
		g.log.Warn("Ns setup refused", "cause", x.Cause, "time_to_wait", wait)
		return wait, true
	case nsap.ErrorIndication:
		g.log.Warn("Error Indication from the SenF", "cause", x.Cause, "diag", x.Diag)
		return 0, false
	case nsap.RANConfigurationUpdateAcknowledge, nsap.RANConfigurationUpdateFailure:
		return 0, false
	}
	if !setup {
		g.sendOrLog(nsap.ErrorIndication{Cause: protocolCause(nsap.ProtoMessageNotCompatibleWithState)}, streamCommon)
		return 0, false
	}
	switch x := m.(type) {
	case nsap.SensingRequest:
		g.initiate(ctx, x)
	case nsap.SensingModificationRequest:
		g.modify(x)
	case nsap.SensingAbort:
		// 8.3.1: terminate the measurement and release its resources
		g.stop(x.MeasurementID)
	default:
		g.sendOrLog(nsap.ErrorIndication{Cause: protocolCause(nsap.ProtoMessageNotCompatibleWithState)}, streamCommon)
	}
	return 0, false
}

// measurement is one running sensing measurement.
type measurement struct {
	id     int
	mode   nsap.ReportingMode
	mu     sync.Mutex
	target area.Area
	perf   *nsap.PerfParams // FFS in TS 38.483 8.3.3: kept, not used
	stop   chan struct{}
	from   uint64 // the hub's result count at the request
}

func (m *measurement) area() area.Area {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.target
}

// targetArea decodes a target area the gNB can serve: inside the frame and
// overlapping its supported area.
func (g *gnb) targetArea(a nsap.Area) (area.Area, bool) {
	t, err := nssource.AreaFromNsAP(a, g.frame)
	if err != nil || !t.Intersects(g.supported) {
		return area.Area{}, false
	}
	return t, true
}

func radioCause(v int) nsap.Cause { return nsap.Cause{Group: nsap.CauseRadioNetwork, Value: v} }

// initiate serves SENSING REQUEST (TS 38.483 8.3.3).
func (g *gnb) initiate(ctx context.Context, x nsap.SensingRequest) {
	fail := func(c nsap.Cause) {
		g.sendOrLog(nsap.SensingFailure{MeasurementID: x.MeasurementID, Cause: c}, streamCommon)
	}
	if x.Type != nsap.MeasurePoints {
		// this gNB reports Level C (points), not Level D (objects)
		fail(radioCause(nsap.RadioMeasurementTypeNotSupported))
		return
	}
	target, ok := g.targetArea(x.Area)
	if !ok {
		fail(radioCause(nsap.RadioRequestedAreaNotSupported))
		return
	}
	g.mu.Lock()
	if _, dup := g.meas[x.MeasurementID]; dup {
		g.mu.Unlock()
		fail(*protocolCause(nsap.ProtoMessageNotCompatibleWithState))
		return
	}
	// results from before the request are not this measurement's
	m := &measurement{id: x.MeasurementID, mode: x.Mode, target: target, perf: x.Perf, stop: make(chan struct{}), from: g.hub.seq()}
	g.meas[m.id] = m
	g.mu.Unlock()
	g.hub.acquire()
	if x.Mode.Kind == nsap.ReportOneTime {
		// the result in the SENSING RESPONSE (8.3.3)
		go func() {
			defer g.hub.release()
			defer g.forget(m.id)
			res, ok := g.hub.next(ctx, m.stop, m.from, false)
			if !ok {
				return
			}
			r := g.results(res.Result, m.area())
			g.sendOrLog(nsap.SensingResponse{MeasurementID: m.id, Results: &r}, streamCommon)
			g.log.Info("one-time measurement answered", "measurement", m.id, "points", count(r))
		}()
		return
	}
	// periodic or event triggered: confirm, then report (8.3.3)
	if err := g.send(nsap.SensingResponse{MeasurementID: m.id}, streamCommon); err != nil {
		g.forget(m.id)
		g.hub.release()
		return
	}
	g.log.Info("measurement started", "measurement", m.id, "mode", modeName(x.Mode))
	go func() {
		defer g.hub.release()
		g.report(ctx, m)
	}()
}

func modeName(m nsap.ReportingMode) string {
	switch m.Kind {
	case nsap.ReportPeriodic:
		return fmt.Sprintf("periodic %d ms", nsap.ReportingIntervals[min(max(m.Interval, 0), len(nsap.ReportingIntervals)-1)])
	case nsap.ReportEventTriggered:
		return fmt.Sprintf("event triggered %v", m.Triggers)
	}
	return "one-time"
}

func count(r nsap.Results) int {
	n := 0
	for _, t := range r.TRPs {
		for _, p := range t.Ports {
			n += len(p.Points)
		}
	}
	return n
}

// report sends the SENSING REPORTs of a periodic or event triggered
// measurement on the reporting stream until it stops.
func (g *gnb) report(ctx context.Context, m *measurement) {
	var ticker *time.Ticker
	var tick <-chan time.Time
	if m.mode.Kind == nsap.ReportPeriodic {
		every := time.Duration(nsap.ReportingIntervals[min(max(m.mode.Interval, 0), len(nsap.ReportingIntervals)-1)]) * time.Millisecond
		ticker = time.NewTicker(every)
		defer ticker.Stop()
		tick = ticker.C
	}
	last := m.from
	present := false
	every := m.mode.Kind == nsap.ReportEventTriggered
	for {
		if tick != nil {
			select {
			case <-ctx.Done():
				return
			case <-m.stop:
				return
			case <-tick:
			}
		}
		// the newest result after the last one reported: a report never
		// repeats a measurement
		res, ok := g.hub.next(ctx, m.stop, last, every)
		if !ok {
			return
		}
		last = res.seq
		r := g.results(res.Result, m.area())
		n := count(r)
		if m.mode.Kind == nsap.ReportEventTriggered {
			// TOSSI conditions (TS 38.483 9.2.1.13 is FFS): 0 an object is
			// detected in the target area, 1 the objects are lost
			now := n > 0
			fire := false
			for _, c := range m.mode.Triggers {
				fire = fire || (c == 0 && now && !present) || (c == 1 && !now && present)
			}
			present = now
			if !fire {
				continue
			}
		}
		if err := g.send(nsap.SensingReport{MeasurementID: m.id, Results: r}, streamReport); err != nil {
			g.log.Warn("report not sent", "measurement", m.id, "err", err)
			return
		}
	}
}

// results are the Level C results of res inside the target area, per TRP
// (TS 38.483 9.2.1.14).
func (g *gnb) results(res Result, target area.Area) nsap.Results {
	var out nsap.Results
	for j, t := range g.cfg.TRPs {
		tf := g.frame.GeodeticToENU(t.At)
		var mine []nsap.Point
		for _, p := range res.Points {
			if p.TRP != j {
				continue
			}
			pos := tf.Add(geo.Direction(p.Az, p.Zen).Scale(p.Range))
			if !target.ContainsENU(pos) {
				continue
			}
			mine = append(mine, nssource.PointTo(p))
		}
		out.TRPs = append(out.TRPs, nsap.TRPMeasurement{TRPID: j + 1, Time: res.Time, Ports: []nsap.PortPoints{{Port: 0, Points: mine}}})
	}
	return out
}

// modify serves SENSING MODIFICATION REQUEST (TS 38.483 8.3.4): the gNB
// applies the new target area, or answers SENSING MODIFICATION FAILURE.
func (g *gnb) modify(x nsap.SensingModificationRequest) {
	g.mu.Lock()
	m, ok := g.meas[x.MeasurementID]
	g.mu.Unlock()
	fail := func(c nsap.Cause) {
		g.sendOrLog(nsap.SensingModificationFailure{MeasurementID: x.MeasurementID, Cause: c}, streamCommon)
	}
	if !ok {
		fail(radioCause(nsap.RadioUnknownMeasurementID))
		return
	}
	var target area.Area
	if x.Area != nil {
		t, ok := g.targetArea(*x.Area)
		if !ok {
			fail(radioCause(nsap.RadioRequestedAreaNotSupported))
			return
		}
		target = t
	}
	m.mu.Lock()
	if x.Area != nil {
		m.target = target
	}
	if x.Perf != nil {
		m.perf = x.Perf
	}
	m.mu.Unlock()
	g.sendOrLog(nsap.SensingModificationResponse{MeasurementID: x.MeasurementID}, streamCommon)
	g.log.Info("measurement modified", "measurement", x.MeasurementID, "area", x.Area != nil)
}

func (g *gnb) forget(id int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.meas, id)
}

func (g *gnb) stop(id int) {
	g.mu.Lock()
	m, ok := g.meas[id]
	delete(g.meas, id)
	g.mu.Unlock()
	if ok {
		close(m.stop)
		g.log.Info("measurement aborted by the SenF", "measurement", id)
	}
}

func (g *gnb) stopAll() {
	g.mu.Lock()
	ms := g.meas
	g.meas = map[int]*measurement{}
	g.mu.Unlock()
	for _, m := range ms {
		close(m.stop)
	}
}

// endAll ends every running measurement with SENSING FAILURE INDICATION
// (TS 38.483 8.3.2: the SenF then considers them terminated).
func (g *gnb) endAll(c nsap.Cause) {
	g.mu.Lock()
	ms := g.meas
	g.meas = map[int]*measurement{}
	g.mu.Unlock()
	for _, m := range ms {
		close(m.stop)
		g.sendOrLog(nsap.SensingFailureIndication{MeasurementID: m.id, Cause: c}, streamCommon)
		g.log.Info("measurement ended by the gNB", "measurement", m.id, "cause", c)
	}
}

// setDSCP marks the association's IP packets (IPv4 TOS, IPv6 traffic
// class) with the code point.
func setDSCP(c *sctp.SCTPConn, dscp int) error {
	rc, err := c.SyscallConn()
	if err != nil {
		return err
	}
	var serr error
	err = rc.Control(func(fd uintptr) {
		tos := (dscp & 0x3f) << 2
		e4 := syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_TOS, tos)
		e6 := syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IPV6, syscall.IPV6_TCLASS, tos)
		if e4 != nil && e6 != nil {
			serr = e4
		}
	})
	if err != nil {
		return err
	}
	return serr
}
