// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/radar"
)

// readCF32 reads interleaved little endian float32 I/Q.
func readCF32(path string) ([]complex64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out := make([]complex64, len(b)/8)
	for i := range out {
		out[i] = complex(math.Float32frombits(binary.LittleEndian.Uint32(b[8*i:])),
			math.Float32frombits(binary.LittleEndian.Uint32(b[8*i+4:])))
	}
	return out, nil
}

// replay runs one CPI of the time domain sensing on a captured downlink,
// starting skip seconds in, with one emulated drone, and prints the result.
func replay(path string, skip float64, seed uint64, ovs, drones int, at float64) error {
	x, err := readCF32(path)
	if err != nil {
		return err
	}
	g := radar.Grid15k(23.04e6, 106)
	c := radar.TDBaseline()
	if ovs > 0 {
		c.RangeOversample = ovs
		c.GuardR, c.TrainR = 2*ovs, 6*ovs
	}
	start := int(skip * g.FS)
	need := g.SymbolStart(c.Occasions+14) + g.HalfSubframe()
	if start+need > len(x) {
		return fmt.Errorf("capture too short: %d samples from %d, need %d", len(x)-start, start, need)
	}
	seg := x[start : start+need]
	off := g.FindOffset(seg)
	trp := radar.TRP{Orient: geo.Orientation{Bearing: 0}}
	pos := geo.Direction(15*radar.Deg, math.Pi/2-15*radar.Deg).Scale(420)
	vel := geo.Vec3{-12, 18, 0}
	rng := rand.New(rand.NewPCG(seed, 1))
	targets := []radar.Target{{Pos: pos, Vel: vel, RCS: 0.05, Phase: 0.4}}
	if drones > 0 {
		// the live agent's orbiting drones (seed 2) at time at
		cl := newCell(geo.Geodetic{Lat: 52.520008, Lon: 13.404954, H: 25}, 0, drones, 2, c)
		targets = nil
		for _, o := range cl.drones {
			targets = append(targets, radar.Target{Pos: o.pos(at), Vel: o.vel(at), RCS: 0.05, Phase: rng.Float64() * 6})
			p := o.pos(at)
			a, z, r := geo.Angles(p)
			fmt.Printf("drone: R %.1f az %.1f zen %.1f vr %.2f\n", r, a/radar.Deg, z/radar.Deg, p.Dot(o.vel(at))/r)
		}
	}
	began := time.Now()
	dets := c.SenseIQ(g, seg, off, 0, trp, targets, rng)
	mid := pos.Add(vel.Scale(float64(off+g.SymbolStart(c.Occasions/2)) / g.FS))
	taz, tzen, tr := geo.Angles(mid)
	fmt.Printf("capture %s, %d samples, grid offset %d, CPI %d symbols, %v\n", path, len(x), off, c.Occasions, time.Since(began).Round(time.Millisecond))
	fmt.Printf("truth: R %.2f m, vr %.3f m/s, az %.2f, zen %.2f\n", tr, mid.Dot(vel)/mid.Norm(), taz/radar.Deg, tzen/radar.Deg)
	for _, d := range dets {
		fmt.Printf("detection: R %.2f m, vr %.3f m/s, az %.2f, zen %.2f, SNR %.1f dB, sigma R %.2f m vr %.3f az %.3f zen %.3f\n",
			d.Range, d.Vr, d.Az/radar.Deg, d.Zen/radar.Deg, 10*math.Log10(d.SNR), d.SigR, d.SigVr, d.SigAz/radar.Deg, d.SigZen/radar.Deg)
	}
	return nil
}
