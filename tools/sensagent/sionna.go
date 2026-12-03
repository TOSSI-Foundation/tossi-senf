// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"os"

	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
)

// sionnaRun is a Sionna RT sensing run as echo paths over time (written by
// tools/sionna/export_paths.py from tossi-isac-sim's sense.py and the
// timeline of its live channel streamer). The monostatic emulator applies
// its paths instead of its own drones: real scene geometry, multipath,
// TR 38.901 target RCS and element patterns, as traced.
type sionnaRun struct {
	CarrierHz  float64      `json:"carrier_hz"`
	CouplingDB float64      `json:"coupling_db"`
	Origin     [2]float64   `json:"origin_lonlat"`
	RX         [3]float64   `json:"rx_enu_m"`
	DT         float64      `json:"dt_s"`
	Duration   float64      `json:"duration_s"`
	Statics    []sionnaPath `json:"statics"`
	Steps      []struct {
		T       float64 `json:"t"`
		Targets []struct {
			Name  string       `json:"name"`
			ENU   []float64    `json:"enu_m"`
			Range float64      `json:"range_m"`
			Vr    float64      `json:"vr_mps"`
			Frame int          `json:"frame"`
			Paths []sionnaPath `json:"paths"`
		} `json:"targets"`
	} `json:"steps"`
}

type sionnaPath struct {
	K         int        `json:"k"`
	Delay     float64    `json:"delay_s"`
	GainDB    float64    `json:"gain_db"`
	DopplerHz float64    `json:"doppler_hz"`
	Arrival   [3]float64 `json:"arrival"`
}

func loadSionna(path string) (*sionnaRun, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s sionnaRun
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("sionna paths %s: %w", path, err)
	}
	if len(s.Steps) < 2 || s.DT <= 0 || s.CarrierHz <= 0 {
		return nil, fmt.Errorf("sionna paths %s: no timeline", path)
	}
	s.Duration = float64(len(s.Steps)) * s.DT
	return &s, nil
}

// rxGeodetic is the receive panel's position: the scene's flat earth (as
// the map and Sionna scene builder place it), the scene's z as height.
func (s *sionnaRun) rxGeodetic() geo.Geodetic {
	lon0, lat0 := s.Origin[0], s.Origin[1]
	k := 111320.0 * math.Cos(lat0*math.Pi/180)
	return geo.Geodetic{Lat: lat0 + s.RX[1]/111320.0, Lon: lon0 + s.RX[0]/k, H: s.RX[2]}
}

// echoPath is one echo path for one block of radio time: delay at the
// block's start, centre and end, complex amplitude (relative to the
// transmitted amplitude) and arrival direction.
type echoPath struct {
	tauS, tauM, tauE float64
	amp              complex128
	dir              geo.Vec3
}

// step returns the timeline step index of radio time t (the run loops).
func (s *sionnaRun) step(t float64) (int, float64) {
	tl := math.Mod(t, s.Duration)
	if tl < 0 {
		tl += s.Duration
	}
	i := min(int(tl/s.DT), len(s.Steps)-1)
	return i, tl - float64(i)*s.DT
}

// pathPhase is a path's fixed phase (the target's scattering phase, drawn
// anew with each traced frame as TR 38.901's random phases are).
func pathPhase(name string, frame, k int) float64 {
	h := fnv.New64a()
	fmt.Fprintf(h, "%s/%d/%d", name, frame, k)
	return 2 * math.Pi * float64(h.Sum64()%1000003) / 1000003
}

// paths returns every echo path in the block of radio time [ts, te): the
// targets' (delay interpolated between steps when the next step holds the
// same path of the same traced frame, else moved by its Doppler) and the
// static scene's.
func (s *sionnaRun) paths(ts, te float64) []echoPath {
	tm := (ts + te) / 2
	i, dt := s.step(tm)
	j := (i + 1) % len(s.Steps)
	var out []echoPath
	cur, nxt := s.Steps[i], s.Steps[j]
	for ti, tg := range cur.Targets {
		for _, p := range tg.Paths {
			slope := -p.DopplerHz / s.CarrierHz // d tau / dt
			if ti < len(nxt.Targets) && nxt.Targets[ti].Frame == tg.Frame && j > i {
				for _, q := range nxt.Targets[ti].Paths {
					if q.K == p.K {
						slope = (q.Delay - p.Delay) / s.DT
						break
					}
				}
			}
			tau := func(t float64) float64 { return p.Delay + slope*(t-tm+dt) }
			amp := math.Pow(10, p.GainDB/20)
			out = append(out, echoPath{tauS: tau(ts), tauM: tau(tm), tauE: tau(te),
				amp: complex(amp*math.Cos(pathPhase(tg.Name, tg.Frame, p.K)), amp*math.Sin(pathPhase(tg.Name, tg.Frame, p.K))),
				dir: geo.Vec3{p.Arrival[0], p.Arrival[1], p.Arrival[2]}})
		}
	}
	for k, p := range s.Statics {
		amp := math.Pow(10, p.GainDB/20)
		ph := pathPhase("static", 0, k)
		out = append(out, echoPath{tauS: p.Delay, tauM: p.Delay, tauE: p.Delay,
			amp: complex(amp*math.Cos(ph), amp*math.Sin(ph)), dir: geo.Vec3{p.Arrival[0], p.Arrival[1], p.Arrival[2]}})
	}
	return out
}

// truthAt returns the targets' position relative to the receive panel
// (scene ENU, North up) and radial velocity at radio time t.
func (s *sionnaRun) truthAt(t float64) (pos []geo.Vec3, vr []float64) {
	i, _ := s.step(t)
	for _, tg := range s.Steps[i].Targets {
		if len(tg.ENU) < 3 {
			continue
		}
		pos = append(pos, geo.Vec3{tg.ENU[0] - s.RX[0], tg.ENU[1] - s.RX[1], tg.ENU[2] - s.RX[2]})
		vr = append(vr, tg.Vr)
	}
	return pos, vr
}
