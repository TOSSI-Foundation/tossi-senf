// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package ns is the SenF end of the Ns interface (TS 38.480 to 38.483
// V0.1.0): SCTP associations opened by the gNBs (TS 38.482 clause 7), the
// interface management procedures (Ns Setup, RAN Configuration Update,
// Error Indication, TS 38.483 8.2) and the transport of the sensing
// procedures (8.3) for the sensing source.
package ns

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/nsap"
	"github.com/ishidawataru/sctp"
)

// Config of the Ns endpoint.
type Config struct {
	BindAddress string
	Port        int    // SCTP port; NsAP has none assigned yet (TS 38.482 clause 7)
	PPID        uint32 // NsAP payload protocol id; not assigned by IANA yet
	Streams     uint16 // outbound streams offered
	SenFName    string
	// ResponseTimeout bounds the wait for SENSING RESPONSE and the other
	// class 1 answers.
	ResponseTimeout time.Duration
}

// GNB is a registered gNB.
type GNB struct {
	ID    nsap.GlobalGNBID
	Key   string // printable Global gNB ID
	Name  string
	Areas []nsap.Area
	TRPs  []nsap.TRPInfo
	conn  *association
}

// Handler receives what gNBs send for a measurement.
type Handler interface {
	Report(g *GNB, m nsap.SensingReport, at time.Time)
	Failed(g *GNB, measurementID int, cause nsap.Cause)
}

// Server is the Ns endpoint.
type Server struct {
	cfg Config
	log *slog.Logger
	ln  *sctp.SCTPListener

	mu       sync.Mutex
	gnbs     map[string]*GNB
	handlers map[measKey]Handler
	nextID   map[string]int
	watchers []func(*GNB, bool)
}

type measKey struct {
	gnb string
	id  int
}

// Key prints a Global gNB ID as PLMN-gNBID/bits.
func Key(g nsap.GlobalGNBID) string {
	return fmt.Sprintf("%x-%d/%d", g.PLMN, g.ID, g.Bits)
}

// Listen opens the SCTP listener.
func Listen(cfg Config, log *slog.Logger) (*Server, error) {
	if cfg.ResponseTimeout == 0 {
		cfg.ResponseTimeout = 5 * time.Second
	}
	if cfg.Streams == 0 {
		cfg.Streams = 4
	}
	ip, err := net.ResolveIPAddr("ip", cfg.BindAddress)
	if err != nil {
		return nil, err
	}
	addr := &sctp.SCTPAddr{IPAddrs: []net.IPAddr{*ip}, Port: cfg.Port}
	ln, err := sctp.ListenSCTPExt("sctp", addr, sctp.InitMsg{NumOstreams: cfg.Streams, MaxInstreams: cfg.Streams})
	if err != nil {
		return nil, fmt.Errorf("ns: listen %s: %w", net.JoinHostPort(cfg.BindAddress, strconv.Itoa(cfg.Port)), err)
	}
	return &Server{cfg: cfg, log: log.With("part", "ns"), ln: ln, gnbs: map[string]*GNB{}, handlers: map[measKey]Handler{}, nextID: map[string]int{}}, nil
}

// StatusNumbers returns the Ns numbers for the TossiCore status line: the gNBs set up and their measurements.
func (s *Server) StatusNumbers() []any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return []any{"gnbs", len(s.gnbs), "measurements", len(s.handlers)}
}

// Addr returns the listening address.
func (s *Server) Addr() net.Addr { return s.ln.Addr() }

// Watch registers a callback for gNBs set up (up true) or lost.
func (s *Server) Watch(f func(*GNB, bool)) {
	s.mu.Lock()
	s.watchers = append(s.watchers, f)
	s.mu.Unlock()
}

// Serve accepts associations until ctx ends.
func (s *Server) Serve(ctx context.Context) error {
	go func() {
		<-ctx.Done()
		_ = s.ln.Close() // unblocks Accept
	}()
	for {
		c, err := s.ln.AcceptSCTP()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if err := c.SubscribeEvents(sctp.SCTP_EVENT_DATA_IO); err != nil {
			s.log.Warn("SCTP events not subscribed", "err", err)
		}
		a := &association{srv: s, conn: c, log: s.log.With("peer", c.RemoteAddr().String()), pending: map[pendKey]chan nsap.Message{}}
		go a.run()
	}
}

// GNBs returns the registered gNBs.
func (s *Server) GNBs() []*GNB {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*GNB, 0, len(s.gnbs))
	for _, g := range s.gnbs {
		out = append(out, g)
	}
	return out
}

// association is one SCTP association with a gNB.
type association struct {
	srv  *Server
	conn *sctp.SCTPConn
	log  *slog.Logger
	gnb  *GNB

	wmu     sync.Mutex
	pmu     sync.Mutex
	pending map[pendKey]chan nsap.Message
}

type pendKey struct{ proc, meas int }

func (a *association) send(m nsap.Message) error {
	b, err := nsap.Encode(m)
	if err != nil {
		return err
	}
	a.wmu.Lock()
	defer a.wmu.Unlock()
	// non report procedures use stream 0 (TS 38.482 clause 7)
	_, err = a.conn.SCTPWrite(b, &sctp.SndRcvInfo{Stream: 0, PPID: htonl(a.srv.cfg.PPID)})
	return err
}

// htonl: the SCTP stack sends ppid as given; NsAP asks big endian.
func htonl(v uint32) uint32 { return v>>24 | (v>>8)&0xff00 | (v<<8)&0xff0000 | v<<24 }

func (a *association) run() {
	defer a.close()
	buf := make([]byte, 1<<16)
	for {
		n, _, err := a.conn.SCTPRead(buf)
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				a.log.Info("Ns association closed", "err", err)
			}
			return
		}
		if n == 0 {
			continue
		}
		a.handle(append([]byte(nil), buf[:n]...))
	}
}

func (a *association) close() {
	_ = a.conn.Close()
	s := a.srv
	if a.gnb == nil {
		return
	}
	s.mu.Lock()
	lost := s.gnbs[a.gnb.Key] == a.gnb
	if lost {
		delete(s.gnbs, a.gnb.Key)
	}
	var failed []measKey
	var hs []Handler
	for k, h := range s.handlers {
		if k.gnb == a.gnb.Key && lost {
			failed = append(failed, k)
			hs = append(hs, h)
			delete(s.handlers, k)
		}
	}
	watchers := append([]func(*GNB, bool){}, s.watchers...)
	s.mu.Unlock()
	if !lost {
		return
	}
	a.log.Info("gNB lost", "gnb", a.gnb.Key)
	for i, k := range failed {
		hs[i].Failed(a.gnb, k.id, nsap.Cause{Group: nsap.CauseTransport, Value: 0})
	}
	for _, w := range watchers {
		w(a.gnb, false)
	}
}

func protocolError(v int) *nsap.Cause { return &nsap.Cause{Group: nsap.CauseProtocol, Value: v} }

func (a *association) handle(raw []byte) {
	m, p, err := nsap.Parse(raw)
	if err != nil {
		a.log.Warn("PDU not understood", "err", err)
		ei := nsap.ErrorIndication{Cause: protocolError(nsap.ProtoAbstractSyntaxErrorReject)}
		if p != nil {
			var ie *nsap.IEError
			if errors.As(err, &ie) {
				code := p.ProcedureCode
				trig := int(p.Type)
				ei.Diag = &nsap.CriticalityDiagnostics{
					ProcedureCode: &code, Triggering: &trig,
					IEs: []nsap.IEDiagnostic{{Criticality: ie.Criticality, ID: ie.ID, Missing: ie.Missing}},
				}
			}
		} else {
			ei.Cause = protocolError(nsap.ProtoTransferSyntaxError)
		}
		if serr := a.send(ei); serr != nil {
			a.log.Warn("Error Indication not sent", "err", serr)
		}
		return
	}
	if _, setup := m.(nsap.NsSetupRequest); !setup && a.gnb == nil {
		a.sendOrLog(nsap.ErrorIndication{Cause: protocolError(nsap.ProtoMessageNotCompatibleWithState)})
		return
	}
	now := time.Now()
	switch x := m.(type) {
	case nsap.NsSetupRequest:
		a.setup(x)
	case nsap.RANConfigurationUpdate:
		a.srv.mu.Lock()
		if x.Name != nil {
			a.gnb.Name = x.Name.String()
		}
		if len(x.Areas) > 0 {
			a.gnb.Areas = x.Areas
		}
		if len(x.TRPs) > 0 {
			a.gnb.TRPs = x.TRPs
		}
		a.srv.mu.Unlock()
		a.sendOrLog(nsap.RANConfigurationUpdateAcknowledge{})
		a.log.Info("RAN configuration updated", "gnb", a.gnb.Key)
	case nsap.ErrorIndication:
		a.log.Warn("Error Indication from the gNB", "cause", x.Cause, "diag", x.Diag)
	case nsap.SensingReport:
		if h := a.srv.handler(a.gnb.Key, x.MeasurementID); h != nil {
			h.Report(a.gnb, x, now)
		} else {
			a.log.Warn("report for unknown measurement", "id", x.MeasurementID)
		}
	case nsap.SensingFailureIndication:
		a.srv.mu.Lock()
		h := a.srv.handlers[measKey{a.gnb.Key, x.MeasurementID}]
		delete(a.srv.handlers, measKey{a.gnb.Key, x.MeasurementID})
		a.srv.mu.Unlock()
		if h != nil {
			h.Failed(a.gnb, x.MeasurementID, x.Cause)
		}
	case nsap.SensingResponse:
		a.answer(nsap.ProcSensingInitiation, x.MeasurementID, x)
	case nsap.SensingFailure:
		a.answer(nsap.ProcSensingInitiation, x.MeasurementID, x)
	case nsap.SensingModificationResponse:
		a.answer(nsap.ProcSensingModification, x.MeasurementID, x)
	case nsap.SensingModificationFailure:
		a.answer(nsap.ProcSensingModification, x.MeasurementID, x)
	default:
		a.sendOrLog(nsap.ErrorIndication{Cause: protocolError(nsap.ProtoMessageNotCompatibleWithState)})
	}
}

// sendOrLog sends m and logs a failure: used for answers whose loss the
// gNB notices on its own (no response before its timer).
func (a *association) sendOrLog(m nsap.Message) {
	if err := a.send(m); err != nil {
		a.log.Warn("send failed", "err", err)
	}
}

// setup handles NS SETUP REQUEST (TS 38.483 8.2.1).
func (a *association) setup(x nsap.NsSetupRequest) {
	g := &GNB{ID: x.GNB, Key: Key(x.GNB), Areas: x.Areas, TRPs: x.TRPs, conn: a}
	if x.Name != nil {
		g.Name = x.Name.String()
	}
	s := a.srv
	s.mu.Lock()
	old := s.gnbs[g.Key]
	s.gnbs[g.Key] = g
	watchers := append([]func(*GNB, bool){}, s.watchers...)
	s.mu.Unlock()
	if old != nil && old.conn != a {
		a.log.Info("gNB set up again, previous association replaced", "gnb", g.Key)
		_ = old.conn.conn.Close()
	}
	a.gnb = g
	if err := a.send(nsap.NsSetupResponse{SenFName: nsap.Name{Printable: s.cfg.SenFName}}); err != nil {
		a.log.Warn("Ns Setup Response not sent", "err", err)
		return
	}
	a.log.Info("gNB set up", "gnb", g.Key, "name", g.Name, "areas", len(g.Areas), "trps", len(g.TRPs))
	for _, w := range watchers {
		w(g, true)
	}
}

func (a *association) answer(proc, meas int, m nsap.Message) {
	a.pmu.Lock()
	ch := a.pending[pendKey{proc, meas}]
	delete(a.pending, pendKey{proc, meas})
	a.pmu.Unlock()
	if ch != nil {
		ch <- m
	} else {
		a.log.Warn("unexpected answer", "procedure", proc, "measurement", meas)
	}
}

func (s *Server) handler(gnb string, id int) Handler {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.handlers[measKey{gnb, id}]
}

// ErrFailed is returned when the gNB answered with a failure message.
type ErrFailed struct{ Cause nsap.Cause }

func (e *ErrFailed) Error() string { return "ns: gNB answered failure: " + e.Cause.String() }

// StartMeasurement allocates a measurement ID, sends SENSING REQUEST
// (TS 38.483 8.3.3) and waits for the answer. h receives the reports.
func (s *Server) StartMeasurement(g *GNB, req nsap.SensingRequest, h Handler) (int, *nsap.SensingResponse, error) {
	s.mu.Lock()
	id := s.allocate(g.Key)
	s.handlers[measKey{g.Key, id}] = h
	s.mu.Unlock()
	req.MeasurementID = id
	ans, err := g.conn.request(nsap.ProcSensingInitiation, id, req, s.cfg.ResponseTimeout)
	if err == nil {
		switch x := ans.(type) {
		case nsap.SensingResponse:
			return id, &x, nil
		case nsap.SensingFailure:
			err = &ErrFailed{Cause: x.Cause}
		}
	}
	s.mu.Lock()
	delete(s.handlers, measKey{g.Key, id})
	s.mu.Unlock()
	return 0, nil, err
}

// ModifyMeasurement sends SENSING MODIFICATION REQUEST (8.3.4).
func (s *Server) ModifyMeasurement(g *GNB, req nsap.SensingModificationRequest) error {
	ans, err := g.conn.request(nsap.ProcSensingModification, req.MeasurementID, req, s.cfg.ResponseTimeout)
	if err != nil {
		return err
	}
	if f, ok := ans.(nsap.SensingModificationFailure); ok {
		return &ErrFailed{Cause: f.Cause}
	}
	return nil
}

// AbortMeasurement sends SENSING ABORT (8.3.1).
func (s *Server) AbortMeasurement(g *GNB, id int) {
	s.mu.Lock()
	delete(s.handlers, measKey{g.Key, id})
	s.mu.Unlock()
	if err := g.conn.send(nsap.SensingAbort{MeasurementID: id}); err != nil {
		s.log.Warn("Sensing Abort not sent", "gnb", g.Key, "err", err)
	}
}

// allocate returns a free measurement ID of a gNB (called with s.mu held).
func (s *Server) allocate(gnb string) int {
	for i := 0; i < 65535; i++ {
		s.nextID[gnb] = s.nextID[gnb]%65535 + 1
		id := s.nextID[gnb]
		if _, used := s.handlers[measKey{gnb, id}]; !used {
			return id
		}
	}
	return 0
}

func (a *association) request(proc, meas int, m nsap.Message, timeout time.Duration) (nsap.Message, error) {
	ch := make(chan nsap.Message, 1)
	a.pmu.Lock()
	a.pending[pendKey{proc, meas}] = ch
	a.pmu.Unlock()
	if err := a.send(m); err != nil {
		a.pmu.Lock()
		delete(a.pending, pendKey{proc, meas})
		a.pmu.Unlock()
		return nil, err
	}
	select {
	case ans := <-ch:
		return ans, nil
	case <-time.After(timeout):
		a.pmu.Lock()
		delete(a.pending, pendKey{proc, meas})
		a.pmu.Unlock()
		return nil, fmt.Errorf("ns: no answer to procedure %d from %s within %s", proc, a.gnb.Key, timeout)
	}
}

// Dial is the gNB side of an association, for the fake gNB and tests. A
// loopback peer is reached from the loopback address only (no multi-homing
// over every local address).
//
// bind, when not empty, is the one local address of the association. Without
// it a non-loopback association offers every local address (SCTP
// multihoming), which a NAT in the path (a Kubernetes Service) breaks: the
// peer aborts on the paths it cannot answer.
func Dial(addr string, port int, streams uint16, bind string) (*sctp.SCTPConn, error) {
	ip, err := net.ResolveIPAddr("ip", addr)
	if err != nil {
		return nil, err
	}
	var local *sctp.SCTPAddr
	switch {
	case bind != "":
		lip, err := net.ResolveIPAddr("ip", bind)
		if err != nil {
			return nil, err
		}
		local = &sctp.SCTPAddr{IPAddrs: []net.IPAddr{*lip}}
	case ip.IP.IsLoopback():
		local = &sctp.SCTPAddr{IPAddrs: []net.IPAddr{*ip}}
	}
	return sctp.DialSCTPExt("sctp", local, &sctp.SCTPAddr{IPAddrs: []net.IPAddr{*ip}, Port: port},
		sctp.InitMsg{NumOstreams: streams, MaxInstreams: streams})
}
