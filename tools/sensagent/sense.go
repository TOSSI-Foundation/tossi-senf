// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"math/rand/v2"
	"os"
	"sync"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/fusion"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/radar"
	"github.com/TOSSI-Foundation/tossi-senf/internal/sim"
)

// ring keeps the latest relayed downlink samples, indexed by radio sample
// number (sample 0 is the first one relayed).
type ring struct {
	mu    sync.Mutex
	buf   []complex64
	total int64 // samples relayed so far
}

func newRing(n int) *ring { return &ring{buf: make([]complex64, n)} }

func (r *ring) push(x []complex64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, v := range x {
		r.buf[r.total%int64(len(r.buf))] = v
		r.total++
	}
}

// get copies samples [from, from+n) if they are still held.
func (r *ring) get(from int64, n int) ([]complex64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if from < r.total-int64(len(r.buf)) || from+int64(n) > r.total || from < 0 {
		return nil, false
	}
	out := make([]complex64, n)
	for i := range out {
		out[i] = r.buf[(from+int64(i))%int64(len(r.buf))]
	}
	return out, true
}

func (r *ring) count() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.total
}

// orbit is a drone flying a horizontal circle at constant speed, in the
// cell's ENU frame (relative to the antenna).
type orbit struct {
	cx, cy, r, h, w, ph float64 // centre, radius, height, angular rate (rad/s, sign = direction), phase
}

func (o orbit) pos(t float64) geo.Vec3 {
	a := o.ph + o.w*t
	return geo.Vec3{o.cx + o.r*math.Cos(a), o.cy + o.r*math.Sin(a), o.h}
}

func (o orbit) vel(t float64) geo.Vec3 {
	a := o.ph + o.w*t
	return geo.Vec3{-o.r * o.w * math.Sin(a), o.r * o.w * math.Cos(a), 0}
}

// cell is the emulated sensing TRP of the real gNB: one sector at the
// cell's position.
type cell struct {
	drones   []orbit
	at       geo.Geodetic
	bearing  float64 // rad, counter clockwise from North
	sc       *sim.Scenario
	cfg      radar.Config
	grid     radar.Grid
	ring     *ring
	log      *slog.Logger
	lastCPI  float64
	processT time.Duration
}

// newCell builds the one-site scenario and n drones on orbits in the
// sector.
func newCell(at geo.Geodetic, bearing float64, n int, seed uint64, cfg radar.Config) *cell {
	frame := geo.NewFrame(at)
	radio := sim.Baseline1
	radio.Fc, radio.RSPeriod, radio.MaxRange = cfg.Fc, cfg.Trs(), cfg.RMax
	sc := &sim.Scenario{Frame: frame, Radio: radio}
	sc.Sites = []sim.Site{{ID: "A0", At: at, Boresight: bearing}}
	sc.TRPs = []fusion.TRP{fusion.NewTRP("A0", frame, at, radio.Period())}
	// drones on circles 80 to 200 m in radius around points 330 to 470 m
	// out along the boresight, 40 to 200 m above the antenna, 8 to 25 m/s:
	// they stay in the sector (within about 30 degrees) and 130 to 670 m
	// away for the whole run
	rng := rand.New(rand.NewPCG(seed, 5))
	var drones []orbit
	for len(drones) < n {
		d := 330 + rng.Float64()*140
		off := (rng.Float64()*20 - 10) * radar.Deg
		o := orbit{
			cx: -d * math.Sin(bearing+off), cy: d * math.Cos(bearing+off),
			r: 80 + rng.Float64()*120, h: 40 + rng.Float64()*160, ph: rng.Float64() * 2 * math.Pi,
		}
		o.w = (8 + rng.Float64()*17) / o.r
		if rng.IntN(2) == 0 {
			o.w = -o.w
		}
		drones = append(drones, o)
	}
	return &cell{at: at, bearing: bearing, sc: sc, cfg: cfg, grid: radar.Grid15k(23.04e6, 106), drones: drones}
}

// points senses the latest complete CPI of the relayed downlink (the one
// asked for when it is still held) and returns the Level C points and the
// radio time of its centre (fakegnb.Network.Points).
func (c *cell) points(st float64, rng *rand.Rand) ([]fusion.Point, float64) {
	g := c.grid
	hs := g.HalfSubframe()
	need := g.SymbolStart(c.cfg.Occasions+7) + 2*hs
	fs := g.FS
	from := int64((st-c.cfg.CPI()/2)*fs) - int64(hs)
	for c.ring.count() < from+int64(need) {
		time.Sleep(5 * time.Millisecond)
	}
	if latest := c.ring.count() - int64(need); latest > from {
		from = latest // behind: take the most recent CPI instead
	}
	x, ok := c.ring.get(from, need)
	if !ok {
		c.log.Warn("sensagent: samples no longer held", "from", from)
		return nil, st
	}
	began := time.Now()
	off := g.FindOffset(x)
	t0 := float64(from) / fs // radio time of x[0]
	var targets []radar.Target
	for _, o := range c.drones {
		pos := o.pos(t0)
		if pos.Norm() > c.cfg.RMax+50 {
			continue
		}
		// constant velocity over the 37 ms CPI: the curvature moves a
		// drone under 2 cm off the line
		targets = append(targets, radar.Target{
			Pos: pos, Vel: o.vel(t0),
			RCS:   radar.DrawRCS(rng, c.sc.Radio.RCSMeanDBsm, c.sc.Radio.RCSSpreadDB),
			Phase: rng.Float64() * 2 * math.Pi,
		})
	}
	trp := radar.TRP{Orient: geo.Orientation{Bearing: c.bearing}}
	dets := c.cfg.SenseIQ(g, x, off, 0, trp, targets, rng)
	centre := t0 + float64(off+g.SymbolStart(c.cfg.Occasions/2))/fs
	var pts []fusion.Point
	for _, d := range dets {
		if math.Abs(geo.Wrap(d.Az-c.bearing, 2*math.Pi)) > 60*radar.Deg || c.at.H+d.Range*math.Cos(d.Zen) < 0 {
			continue
		}
		pts = append(pts, fusion.Point{
			TRP: 0, Range: d.Range, Az: d.Az, Zen: d.Zen, Vr: d.Vr,
			SigR: d.SigR, SigAz: d.SigAz, SigZen: d.SigZen, SigVr: d.SigVr, Power: d.SNR,
		})
	}
	c.processT = time.Since(began)
	c.lastCPI = centre
	c.log.Info("sensagent: CPI sensed", "centre_s", math.Round(centre*1000)/1000, "targets", len(targets),
		"detections", len(dets), "points", len(pts), "took", c.processT.Round(time.Millisecond))
	return pts, centre
}

// writeTruth logs the drones' true states (geodetic, ENU velocity) every
// 0.1 s of radio time (tools/score-evidence.py extrapolates from the last
// sample with the velocity: on a circle that is under 1 cm off at 0.1 s).
func writeTruth(ctx context.Context, c *cell, start time.Time, path string, log *slog.Logger) {
	f, err := os.Create(path)
	if err != nil {
		log.Error("truth file", "err", err)
		return
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			st := now.Sub(start).Seconds()
			type drone struct{ Lat, Lon, H, VE, VN, VU float64 }
			var ds []drone
			for _, o := range c.drones {
				g := c.sc.Frame.ENUToGeodetic(o.pos(st))
				v := o.vel(st)
				ds = append(ds, drone{g.Lat, g.Lon, g.H, v[0], v[1], v[2]})
			}
			if err := enc.Encode(map[string]any{"time": now.UTC(), "drones": ds}); err != nil {
				return
			}
		}
	}
}
