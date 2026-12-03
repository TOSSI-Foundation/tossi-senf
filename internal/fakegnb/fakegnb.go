// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package fakegnb emulates gNBs on the Ns interface for tests and
// demonstrations: each emulated gNB is one site of an internal/sim scenario,
// opens an SCTP association to the SenF, runs Ns Setup with its supported
// area and TRPs, answers SENSING REQUEST and sends SENSING REPORTs with the
// Level C points of its TRPs (TS 38.483 V0.1.0, TOSSI-NsAP-Draft). It is the
// gNB the plan calls "fake gNB, Level C from truth".
package fakegnb

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"net"
	"sync"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/fusion"
	"github.com/TOSSI-Foundation/tossi-senf/internal/gad"
	"github.com/TOSSI-Foundation/tossi-senf/internal/ns"
	"github.com/TOSSI-Foundation/tossi-senf/internal/nsap"
	"github.com/TOSSI-Foundation/tossi-senf/internal/nssource"
	"github.com/TOSSI-Foundation/tossi-senf/internal/radar"
	"github.com/TOSSI-Foundation/tossi-senf/internal/sim"
	"github.com/ishidawataru/sctp"
)

const deg = math.Pi / 180

// Network is a set of emulated gNBs sharing one scenario (one truth).
type Network struct {
	Scenario *sim.Scenario
	Start    time.Time // scenario time 0
	PPID     uint32
	Log      *slog.Logger
	// CoverageRadius of the supported area of each gNB, m.
	CoverageRadius float64
	// Waveform, when set, makes the points with the waveform emulation
	// (internal/radar) instead of the Level C error model.
	Waveform *radar.Config
	// Bind is the local address of the SCTP associations (ns.Dial).
	Bind string
	// IDBase is the gNB ID of the first site (default 100); NamePrefix the
	// start of the gNB names (default fake-gnb).
	IDBase     int
	NamePrefix string
	// IDBits is the length of the gNB ID in bits (22 to 32, default 22).
	IDBits int
	// Points, when set, makes the points of a round instead of the
	// scenario's models (waveform mode, used by the sensing agent on a real
	// downlink): st is the scenario time asked for; it returns the points
	// and the scenario time of the CPI centre it used, which stamps the
	// report (the latest CPI when processing is slower than real time).
	Points func(st float64, rng *rand.Rand) ([]fusion.Point, float64)

	mu      sync.Mutex
	rng     *rand.Rand
	seed    uint64
	running []active
}

// NewNetwork returns a network of gNBs for sc.
func NewNetwork(sc *sim.Scenario, start time.Time, seed uint64, log *slog.Logger) *Network {
	return &Network{Scenario: sc, Start: start, Log: log.With("part", "fakegnb"), CoverageRadius: 1000, rng: rand.New(rand.NewPCG(seed, 11)), seed: seed}
}

// Sites groups the scenario's TRPs by gNB: TRPs that share a position are
// one site (three sectors).
func (n *Network) Sites() [][]int {
	var sites [][]int
	for i := range n.Scenario.Sites {
		placed := false
		for k, s := range sites {
			if n.Scenario.Sites[s[0]].At == n.Scenario.Sites[i].At {
				sites[k] = append(sites[k], i)
				placed = true
				break
			}
		}
		if !placed {
			sites = append(sites, []int{i})
		}
	}
	return sites
}

// Run connects all gNBs to the SenF at addr:port and serves them until ctx
// ends.
func (n *Network) Run(ctx context.Context, addr string, port int) error {
	if n.Waveform != nil {
		go n.drive(ctx)
	}
	var wg sync.WaitGroup
	errc := make(chan error, len(n.Sites()))
	for k, trps := range n.Sites() {
		g := &gnb{
			net: n, index: k, trps: trps, meas: map[int]chan struct{}{},
			id: nsap.GlobalGNBID{PLMN: [3]byte{0x00, 0xf1, 0x10}, ID: uint32(n.idBase() + k), Bits: n.idBits()},
		}
		g.log = n.Log.With("gnb", g.id.ID)
		conn, err := ns.Dial(addr, port, 4, n.Bind)
		if err != nil {
			return fmt.Errorf("fakegnb %d: %w", k, err)
		}
		g.conn = conn
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := g.serve(ctx)
			g.log.Info("Ns association ended", "err", err)
			if err != nil && ctx.Err() == nil {
				errc <- err
			}
		}()
	}
	wg.Wait()
	close(errc)
	return <-errc
}

type gnb struct {
	net   *Network
	index int
	trps  []int
	id    nsap.GlobalGNBID
	conn  *sctp.SCTPConn
	log   *slog.Logger
	wmu   sync.Mutex
	mu    sync.Mutex
	meas  map[int]chan struct{}
}

func (g *gnb) send(m nsap.Message, stream uint16) error {
	b, err := nsap.Encode(m)
	if err != nil {
		return err
	}
	g.wmu.Lock()
	defer g.wmu.Unlock()
	ppid := g.net.PPID
	_, err = g.conn.SCTPWrite(b, &sctp.SndRcvInfo{Stream: stream, PPID: ppid>>24 | (ppid>>8)&0xff00 | (ppid<<8)&0xff0000 | ppid<<24})
	return err
}

func (g *gnb) sendOrLog(m nsap.Message, stream uint16) {
	if err := g.send(m, stream); err != nil {
		g.log.Warn("send failed", "err", err)
	}
}

func (g *gnb) setup() nsap.NsSetupRequest {
	sc := g.net.Scenario
	site := sc.Sites[g.trps[0]]
	name := nsap.Name{Printable: fmt.Sprintf("%s-%d", g.net.namePrefix(), g.id.ID)}
	area := nsap.Area{
		Circle:   &nsap.Circle{Reference: gad.EncodePoint(gad.Point{Lat: site.At.Lat, Lon: site.At.Lon}), Radius: int(math.Ceil(g.net.CoverageRadius / 50))},
		Altitude: &nsap.AltitudeRange{Higher: 1000, Lower: -100},
	}
	req := nsap.NsSetupRequest{GNB: g.id, Name: &name, Areas: []nsap.Area{area}}
	for j, i := range g.trps {
		s := sc.Sites[i]
		bearing := int(math.Round(math.Mod(s.Boresight/deg+360, 360)*10)) % 3600
		// the high accuracy position of TS 38.455 9.2.49: the emulated TRP
		// position is exact, so the uncertainty codes are 0 at 68 %
		req.TRPs = append(req.TRPs, nsap.TRPInfo{
			ID: j + 1,
			HA: &nsap.HAPosition{
				Lat: gad.HALatCode(s.At.Lat), Lon: gad.HALonCode(s.At.Lon), Alt: gad.HAAltCode(s.At.H),
				HConf: 68, VConf: 68,
			},
			LCS:           &nsap.LCS{Bearing: bearing},
			UnambiguousVr: int(math.Round(sc.Radio.Period() * 100)),
		})
	}
	return req
}

func (g *gnb) serve(ctx context.Context) error {
	go func() {
		<-ctx.Done()
		_ = g.conn.Close()
	}()
	if err := g.send(g.setup(), 0); err != nil {
		return err
	}
	buf := make([]byte, 1<<16)
	for {
		n, _, err := g.conn.SCTPRead(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
				return nil
			}
			return err
		}
		m, _, err := nsap.Parse(buf[:n])
		if err != nil {
			g.log.Warn("PDU not understood", "err", err)
			continue
		}
		switch x := m.(type) {
		case nsap.NsSetupResponse:
			g.log.Info("Ns set up", "senf", x.SenFName.String())
		case nsap.NsSetupFailure:
			return fmt.Errorf("fakegnb: Ns setup refused: %s", x.Cause)
		case nsap.SensingRequest:
			g.start(ctx, x)
		case nsap.SensingModificationRequest:
			g.sendOrLog(nsap.SensingModificationResponse{MeasurementID: x.MeasurementID}, 0)
		case nsap.SensingAbort:
			g.stop(x.MeasurementID)
		case nsap.RANConfigurationUpdateAcknowledge, nsap.ErrorIndication:
		}
	}
}

func (g *gnb) start(ctx context.Context, x nsap.SensingRequest) {
	if x.Type != nsap.MeasurePoints {
		g.sendOrLog(nsap.SensingFailure{
			MeasurementID: x.MeasurementID,
			Cause:         nsap.Cause{Group: nsap.CauseRadioNetwork, Value: nsap.RadioMeasurementTypeNotSupported},
		}, 0)
		return
	}
	if x.Mode.Kind == nsap.ReportOneTime {
		res := g.results(time.Now())
		if g.net.Waveform != nil {
			now := time.Now()
			g.net.mu.Lock()
			rng := rand.New(rand.NewPCG(g.net.rng.Uint64(), uint64(x.MeasurementID)))
			g.net.mu.Unlock()
			// the CPI that has just ended, stamped at its centre
			st := now.Sub(g.net.Start).Seconds() - g.net.Waveform.CPI()/2
			res = g.resultsFrom(g.net.WaveformPoints(st, rng), g.net.Start.Add(time.Duration(st*float64(time.Second))))
		}
		g.sendOrLog(nsap.SensingResponse{MeasurementID: x.MeasurementID, Results: &res}, 0)
		return
	}
	if err := g.send(nsap.SensingResponse{MeasurementID: x.MeasurementID}, 0); err != nil {
		return
	}
	stop := make(chan struct{})
	g.mu.Lock()
	g.meas[x.MeasurementID] = stop
	g.mu.Unlock()
	every := time.Duration(nsap.ReportingIntervals[min(x.Mode.Interval, len(nsap.ReportingIntervals)-1)]) * time.Millisecond
	if g.net.Waveform != nil {
		g.net.mu.Lock()
		g.net.running = append(g.net.running, active{g: g, id: x.MeasurementID, interval: every})
		g.net.mu.Unlock()
		g.log.Info("sensing started (waveform)", "measurement", x.MeasurementID, "interval", every)
		return
	}
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stop:
				return
			case now := <-t.C:
				// reports on stream 1, a stream reserved for measurement
				// reporting (TS 38.482 clause 7)
				if err := g.send(nsap.SensingReport{MeasurementID: x.MeasurementID, Results: g.results(now)}, 1); err != nil {
					return
				}
			}
		}
	}()
	g.log.Info("sensing started", "measurement", x.MeasurementID, "interval", every)
}

func (g *gnb) stop(id int) {
	g.net.mu.Lock()
	for i, m := range g.net.running {
		if m.g == g && m.id == id {
			g.net.running = append(g.net.running[:i], g.net.running[i+1:]...)
			g.log.Info("sensing aborted (waveform)", "measurement", id)
			break
		}
	}
	g.net.mu.Unlock()
	g.mu.Lock()
	defer g.mu.Unlock()
	if c, ok := g.meas[id]; ok {
		close(c)
		delete(g.meas, id)
		g.log.Info("sensing aborted", "measurement", id)
	}
}

// results are the Level C points of this gNB's TRPs at wall clock time now.
func (g *gnb) results(now time.Time) nsap.Results {
	n := g.net
	st := now.Sub(n.Start).Seconds()
	n.mu.Lock()
	pts := n.Scenario.Points(n.rng, st)
	n.mu.Unlock()
	ntp := nssource.TimeToNTP(now)
	ms := now.UnixMilli()
	ts := nsap.TimeStamp{SFN: int((ms / 10) % 1024), SCS: 1, Slot: int((ms % 10) * 2), NTP: &ntp}
	var out nsap.Results
	for j, i := range g.trps {
		var mine []nsap.Point
		for _, p := range pts {
			if p.TRP == i {
				mine = append(mine, nssource.PointTo(p))
			}
		}
		out.TRPs = append(out.TRPs, nsap.TRPMeasurement{TRPID: j + 1, Time: ts, Ports: []nsap.PortPoints{{Port: 0, Points: mine}}})
	}
	return out
}

func (n *Network) idBase() int {
	if n.IDBase > 0 {
		return n.IDBase
	}
	return 100
}

func (n *Network) idBits() int {
	if n.IDBits >= 22 && n.IDBits <= 32 {
		return n.IDBits
	}
	return 22
}

func (n *Network) namePrefix() string {
	if n.NamePrefix != "" {
		return n.NamePrefix
	}
	return "fake-gnb"
}
