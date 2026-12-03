// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package sim makes ground truth and Level C reports for tests and the fake
// gNB: the TR 38.765 Annex A UAV scenario and the point generator of
// docs/senf-math.md 7.1, 7.3 and 7.3a. It is a test model, not part of the
// SenF processing.
package sim

import (
	"math"
	"math/rand/v2"

	"github.com/TOSSI-Foundation/tossi-senf/internal/fusion"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
)

const deg = math.Pi / 180

// Radio holds the sensing link parameters (TR 38.765 baseline 1 defaults).
type Radio struct {
	Fc, Bandwidth, SCS float64 // Hz
	TxPowerDBm         float64
	ArrayGainDB        float64 // Tx and Rx each, dBi
	NoiseFigureDB      float64
	ProcGainDB         float64 // coherent processing gain
	ThresholdDB        float64 // CFAR threshold on the post processing SNR
	CPI                float64 // s
	RSPeriod           float64 // s, sensing occasion spacing (Doppler ambiguity)
	Elements           int     // elements per row of the URA
	RCSMeanDBsm        float64 // sigma_M
	RCSSpreadDB        float64 // std of 10 lg sigma_S
	MaxRange           float64 // m
	MultipathP         float64
	FalsePerRound      float64 // Poisson mean per TRP and round
	SigmaScale         float64 // reported sigma = true sigma * SigmaScale
	AngleFloorDeg      float64 // azimuth error floor, degrees
	ZenithFloorDeg     float64 // zenith error floor, degrees
}

// Baseline1 is TR 38.765 table 6.2-1 baseline configuration 1 (52 dBm,
// 4 GHz, 100 MHz, 8x8 array), with a CPI of 128 occasions of 1 ms as in
// [NIST-M] and a processing gain of 128 occasions x 3276 / 2 subcarriers
// (comb 2) in a 10 % sensing resource share.
var Baseline1 = Radio{
	Fc: 4e9, Bandwidth: 100e6, SCS: 30e3, TxPowerDBm: 52, ArrayGainDB: 8 + 10*math.Log10(64),
	NoiseFigureDB: 5, ProcGainDB: 10 * math.Log10(128*3276/2*0.1), ThresholdDB: 13,
	CPI: 0.128, RSPeriod: 0.5e-3, Elements: 8, RCSMeanDBsm: -12.81, RCSSpreadDB: 3.74,
	MaxRange: 1000, MultipathP: 0.3, FalsePerRound: 0.5, SigmaScale: 1, AngleFloorDeg: 0.25, ZenithFloorDeg: 0.25,
}

// NISTCalibrated is Baseline1 with the processing gain, angle error floors
// and false point rate set so that one TRP's own detections reproduce the
// single TRP results of Varshney et al., arXiv:2604.26113, table I (52 dBm,
// (0.5, 0.5) lambda): missed detection 18.5 %, false alarm 26 %, 90 %
// horizontal error 8.5 m, vertical 4.25 m, radial velocity 0.15 m/s. The
// generator gives 17.1 %, 27.4 %, 8.59 m, 4.19 m and about 0.14 m/s
// (tools/simeval, 300 drops, seed 1).
var NISTCalibrated = func() Radio {
	r := Baseline1
	r.ProcGainDB, r.AngleFloorDeg, r.ZenithFloorDeg, r.FalsePerRound = 12.5, 1.4, 0.7, 0.9
	return r
}()

// NISTCalibrated37 is the same for TR 38.765 baseline 2 (37 dBm), matched
// to the 37 dBm single TRP row of the same table (18.8 %, 31 %, 10.75 m,
// 6.15 m); the generator gives 19.9 %, 31.4 %, 10.86 m, 5.96 m.
var NISTCalibrated37 = func() Radio {
	r := Baseline1
	r.TxPowerDBm, r.ProcGainDB, r.AngleFloorDeg, r.ZenithFloorDeg, r.FalsePerRound = 37, 27.5, 1.75, 1.0, 1.15
	return r
}()

// Lambda returns the wavelength.
func (r Radio) Lambda() float64 { return geo.SpeedOfLight / r.Fc }

// Period returns the unambiguous radial velocity interval lambda/(2 T_rs).
func (r Radio) Period() float64 { return r.Lambda() / (2 * r.RSPeriod) }

// Site is one sectorized TRP.
type Site struct {
	ID        string
	At        geo.Geodetic
	Boresight float64 // azimuth of the sector, radians counter clockwise from North
}

// Target is a true object moving at constant velocity.
type Target struct {
	Pos, Vel geo.Vec3 // in the working frame
}

// At returns the target position after dt seconds.
func (t Target) At(dt float64) geo.Vec3 { return t.Pos.Add(t.Vel.Scale(dt)) }

// Scenario is a deployment, a working frame and targets.
type Scenario struct {
	Frame   geo.Frame
	Sites   []Site
	TRPs    []fusion.TRP
	Radio   Radio
	Targets []Target
}

// UMaAV builds TR 38.765 Annex A UMa-AV: 7 hexagonal sites, 500 m apart,
// 25 m high, three sectors each (boresights 30, 150, 270 degrees in the
// ENU azimuth counted from East, as TR 38.901; converted here to the
// North based azimuth of docs/senf-math.md 1.5).
func UMaAV(origin geo.Geodetic, isd float64, r Radio) *Scenario {
	s := &Scenario{Frame: geo.NewFrame(origin), Radio: r}
	centres := []geo.Vec3{{0, 0, 0}}
	for k := 0; k < 6; k++ {
		a := float64(k)*60*deg + 30*deg
		centres = append(centres, geo.Vec3{isd * math.Cos(a), isd * math.Sin(a), 0})
	}
	for si, c := range centres {
		at := s.Frame.ENUToGeodetic(geo.Vec3{c[0], c[1], 25})
		for _, b := range []float64{30, 150, 270} {
			// from East counter clockwise to North counter clockwise
			nb := math.Mod((b-90)*deg+2*math.Pi, 2*math.Pi)
			id := string(rune('A'+si)) + string(rune('0'+int(b/120)))
			s.Sites = append(s.Sites, Site{ID: id, At: at, Boresight: nb})
			s.TRPs = append(s.TRPs, fusion.NewTRP(id, s.Frame, at, r.Period()))
		}
	}
	return s
}

// DropTargets places n targets per sector of the centre site (TR 38.765
// Annex A): uniform in the sector out to the cell radius, 25 to 300 m
// high, horizontal speed uniform in 0 to 50 m/s with a random heading, no
// vertical speed, at least 10 m from the gNB and from each other.
func (s *Scenario) DropTargets(rng *rand.Rand, n int, cellRadius float64) {
	s.Targets = nil
	centre := s.TRPs[0].Pos
	for sec := 0; sec < 3; sec++ {
		bs := s.Sites[sec].Boresight
		for k := 0; k < n; k++ {
			for tries := 0; tries < 1000; tries++ {
				az := bs + (rng.Float64()*120-60)*deg
				rad := cellRadius * math.Sqrt(rng.Float64())
				u := geo.Direction(az, 90*deg)
				p := geo.Vec3{centre[0] + rad*u[0], centre[1] + rad*u[1], 25 + rng.Float64()*275}
				if p.Sub(centre).Norm() < 10 || tooClose(s.Targets, p) {
					continue
				}
				sp, hd := rng.Float64()*50, rng.Float64()*2*math.Pi
				s.Targets = append(s.Targets, Target{Pos: p, Vel: geo.Vec3{sp * math.Cos(hd), sp * math.Sin(hd), 0}})
				break
			}
		}
	}
}

func tooClose(ts []Target, p geo.Vec3) bool {
	for _, t := range ts {
		if t.Pos.Sub(p).Norm() < 10 {
			return true
		}
	}
	return false
}

// local returns the target direction and range in the TRP's own ENU frame.
func (s *Scenario) local(i int, p geo.Vec3) (az, zen, rng float64) {
	site := s.Sites[i]
	lf := geo.NewFrame(site.At)
	d := lf.ToENU(s.Frame.FromENU(p))
	return geo.Angles(d)
}

// Covers reports whether TRP i covers the working frame position p.
func (s *Scenario) Covers(i int, p geo.Vec3) bool {
	az, zen, rng := s.local(i, p)
	if rng > s.Radio.MaxRange || rng < 10 || zen > 100*deg {
		return false
	}
	return math.Abs(geo.Wrap(az-s.Sites[i].Boresight, 2*math.Pi)) <= 60*deg
}

// Covering counts the TRPs that cover p (for the vote of 4.4).
func (s *Scenario) Covering(p geo.Vec3) int {
	n := 0
	for i := range s.TRPs {
		if s.Covers(i, p) {
			n++
		}
	}
	return n
}

// elementGainDB is the TR 38.901 table 7.3-1 element pattern relative to
// its maximum: zenith zen (90 degrees = horizon) and azimuth off boresight
// phi, 65 degree beamwidths, 30 dB floors; boresight horizontal
// (mechanical tilt 90 degrees, no electrical tilt, TR 38.765 Annex A).
func elementGainDB(zen, phi float64) float64 {
	v := (zen/deg - 90) / 65
	h := phi / deg / 65
	av := -math.Min(12*v*v, 30)
	ah := -math.Min(12*h*h, 30)
	return -math.Min(-(av + ah), 30)
}

// snr returns the post processing SNR (linear) of a target at range rng,
// zenith zen and azimuth phi off the sector boresight.
func (s *Scenario) snr(rng, zen, phi, rcs float64) float64 {
	r := s.Radio
	lam := r.Lambda()
	pattern := 2 * elementGainDB(zen, phi) // transmit and receive
	prDBm := r.TxPowerDBm + 2*r.ArrayGainDB + pattern + 20*math.Log10(lam) + 10*math.Log10(rcs) -
		30*math.Log10(4*math.Pi) - 40*math.Log10(rng)
	noiseDBm := -174 + 10*math.Log10(r.Bandwidth) + r.NoiseFigureDB
	return math.Pow(10, (prDBm-noiseDBm+r.ProcGainDB)/10)
}

// sigmas returns the error standard deviations of docs/senf-math.md 7.3a.
func (s *Scenario) sigmas(snr float64) (sr, sv, sa, sz float64) {
	r := s.Radio
	n := r.Bandwidth / r.SCS
	m := r.CPI / r.RSPeriod
	crlbR := geo.SpeedOfLight / (4 * math.Pi * r.SCS) * math.Sqrt(6/(snr*n*(n*n-1)*m))
	crlbV := geo.SpeedOfLight / (4 * math.Pi * r.Fc * r.RSPeriod) * math.Sqrt(6/(snr*m*(m*m-1)*n))
	dr := geo.SpeedOfLight / (2 * r.Bandwidth)
	dv := r.Lambda() / (2 * r.CPI)
	sr = math.Max(crlbR, dr/math.Sqrt(12))
	sv = math.Max(crlbV, dv/math.Sqrt(12))
	bw := 102.0 / float64(r.Elements) * deg
	sa = math.Max(bw/(1.6*math.Sqrt(2*snr)), r.AngleFloorDeg*deg)
	sz = math.Max(bw/(1.6*math.Sqrt(2*snr)), r.ZenithFloorDeg*deg)
	return sr, sv, sa, sz
}

// Points returns the Level C points of all TRPs for the targets at time dt
// after the drop (docs/senf-math.md 7.3a).
func (s *Scenario) Points(rng *rand.Rand, dt float64) []fusion.Point {
	r := s.Radio
	thr := math.Pow(10, r.ThresholdDB/10)
	mu := -math.Ln10 / 20 * r.RCSSpreadDB * r.RCSSpreadDB
	var pts []fusion.Point
	for i := range s.TRPs {
		lf := geo.NewFrame(s.Sites[i].At)
		for _, tg := range s.Targets {
			p := tg.At(dt)
			if !s.Covers(i, p) {
				continue
			}
			az, zen, rr := s.local(i, p)
			rcs := math.Pow(10, (r.RCSMeanDBsm+mu+rng.NormFloat64()*r.RCSSpreadDB)/10)
			snr := s.snr(rr, zen, geo.Wrap(az-s.Sites[i].Boresight, 2*math.Pi), rcs)
			if snr < thr {
				continue
			}
			// radial velocity in the TRP frame
			los := lf.Rotate(s.Frame.Unrotate(p.Sub(s.TRPs[i].Pos)))
			vel := lf.Rotate(s.Frame.Unrotate(tg.Vel))
			vr := los.Dot(vel) / los.Norm()
			// removed with the static clutter (slow time mean removal): inside
			// the zero Doppler cell, modulo the ambiguity
			if math.Abs(geo.Wrap(vr, r.Period())) < r.Lambda()/(2*r.CPI) {
				continue
			}
			sr, sv, sa, sz := s.sigmas(snr)
			pt := fusion.Point{
				TRP:   i,
				Range: rr + rng.NormFloat64()*sr, Az: az + rng.NormFloat64()*sa, Zen: zen + rng.NormFloat64()*sz,
				Vr:   geo.Wrap(vr+rng.NormFloat64()*sv, r.Period()),
				SigR: sr * r.SigmaScale, SigAz: sa * r.SigmaScale, SigZen: sz * r.SigmaScale, SigVr: sv * r.SigmaScale,
				Power: snr,
			}
			pts = append(pts, pt)
			if rng.Float64() < r.MultipathP {
				mp := pt
				mp.Range += 3 + rng.Float64()*7
				mp.Power = snr * math.Pow(10, -(6+rng.Float64()*6)/10)
				pts = append(pts, mp)
			}
		}
		for k := poisson(rng, r.FalsePerRound); k > 0; k-- {
			bs := s.Sites[i].Boresight
			sr, sv, sa, sz := s.sigmas(thr * 1.2)
			pts = append(pts, fusion.Point{
				TRP:   i,
				Range: 10 + rng.Float64()*(r.MaxRange-10), Az: bs + (rng.Float64()*120-60)*deg,
				Zen: (10 + rng.Float64()*85) * deg, Vr: (rng.Float64() - 0.5) * r.Period(),
				SigR: sr, SigAz: sa, SigZen: sz, SigVr: sv, Power: thr * 1.2,
			})
		}
	}
	return pts
}

func poisson(rng *rand.Rand, mean float64) int {
	l, k, p := math.Exp(-mean), 0, 1.0
	for {
		p *= rng.Float64()
		if p <= l {
			return k
		}
		k++
	}
}
