// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package nssource is the service.Source over the Ns interface: it selects
// the gNBs that serve a target area (TS 23.137 5.2.2), runs the sensing
// procedures with them (TS 38.483 8.3) and turns their reports into rounds
// of Level C points for the SenF processing.
package nssource

import (
	"math"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/area"
	"github.com/TOSSI-Foundation/tossi-senf/internal/fusion"
	"github.com/TOSSI-Foundation/tossi-senf/internal/gad"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/models"
	"github.com/TOSSI-Foundation/tossi-senf/internal/nsap"
	"github.com/TOSSI-Foundation/tossi-senf/internal/stat"
)

const deg = math.Pi / 180

// Defaults used when a point carries no uncertainty (the calibrated values
// of internal/sim NISTCalibrated: 1.4 and 0.7 degree, docs/senf-log.md).
type Defaults struct {
	SigmaRange, SigmaVr, SigmaAz, SigmaZen float64 // m, m/s, rad, rad
}

// DefaultSigmas are the defaults.
var DefaultSigmas = Defaults{SigmaRange: 0.43, SigmaVr: 0.085, SigmaAz: 1.4 * deg, SigmaZen: 0.7 * deg}

// PointFrom converts an NsAP point (TOSSI-NsAP-Draft units) to a fusion
// point of TRP index trp.
func PointFrom(p nsap.Point, trp int, d Defaults) fusion.Point {
	fp := fusion.Point{
		TRP:   trp,
		Range: float64(p.Range) / 10, Vr: float64(p.RadialVelocity) / 100,
		Az: float64(p.Azimuth) / 10 * deg, Zen: float64(p.Zenith) / 10 * deg,
		Power: math.Pow(10, float64(p.Power)/100),
		SigR:  d.SigmaRange, SigVr: d.SigmaVr, SigAz: d.SigmaAz, SigZen: d.SigmaZen,
	}
	if u := p.Uncertainty; u != nil {
		// the reported error and the IE's quantization (step^2/12) are
		// independent and add; the second also keeps the covariance regular
		// for a reported zero (docs/senf-math.md 4.1)
		fp.SigR = math.Hypot(float64(u.Range)/100, 0.1/math.Sqrt(12))
		fp.SigVr = math.Hypot(float64(u.RadialVelocity)/1000, 0.01/math.Sqrt(12))
		fp.SigAz = math.Hypot(float64(u.Azimuth)/100, 0.1/math.Sqrt(12)) * deg
		fp.SigZen = math.Hypot(float64(u.Zenith)/100, 0.1/math.Sqrt(12)) * deg
	}
	return fp
}

// PointTo converts a fusion point to NsAP units, rounding and clamping to
// the ranges of PointItem.
func PointTo(p fusion.Point) nsap.Point {
	// a value that is not a number encodes as hi (for an uncertainty: as
	// large as the IE allows)
	clamp := func(v float64, lo, hi int) int {
		if math.IsNaN(v) {
			return hi
		}
		return int(math.Max(float64(lo), math.Min(float64(hi), math.Round(v))))
	}
	az := math.Mod(p.Az/deg, 360)
	if az < 0 {
		az += 360
	}
	out := nsap.Point{
		Range: clamp(p.Range*10, 0, 65535), RadialVelocity: clamp(p.Vr*100, -20000, 20000),
		Azimuth: clamp(az*10, 0, 3600) % 3600, Zenith: clamp(p.Zen/deg*10, 0, 1800),
		Power: clamp(100*math.Log10(math.Max(p.Power, 1e-15)), -1500, 1500),
		Uncertainty: &nsap.PointUncertainty{
			Range: clamp(p.SigR*100, 0, 10000), RadialVelocity: clamp(p.SigVr*1000, 0, 10000),
			Azimuth: clamp(p.SigAz/deg*100, 0, 3600), Zenith: clamp(p.SigZen/deg*100, 0, 3600),
		},
	}
	return out
}

// TRPFrom builds the fusion TRP of an NsAP TRP information item in frame.
// The position's quantization (and, for the high accuracy form, its stated
// uncertainty) becomes the TRP position variance (docs/senf-math.md 4.1).
func TRPFrom(id string, t nsap.TRPInfo, frame geo.Frame) (fusion.TRP, geo.Geodetic, bool) {
	var at geo.Geodetic
	var latStep, lonStep, altStep, sigH, sigV float64
	if h := t.HA; h != nil {
		at = geo.Geodetic{Lat: gad.HALat(h.Lat), Lon: gad.HALon(h.Lon), H: gad.HAAlt(h.Alt)}
		latStep, lonStep, altStep = gad.HALatStep, gad.HALonStep, gad.HAAltStep
		// TS 23.032 6.2a uncertainty at the stated confidence: one sigma of
		// a 2D (horizontal) and a 1D (vertical) normal
		if c := float64(h.HConf) / 100; c > 0 && c < 1 {
			sigH = gad.HAUncertainty(h.SemiMajor) / math.Sqrt(-2*math.Log(1-c))
		}
		if c := float64(h.VConf) / 100; c > 0 && c < 1 {
			sigV = gad.HAUncertainty(h.UncAlt) / stat.NormalQuantile(0.5+c/2)
		}
	} else {
		s, err := gad.Decode(t.Position)
		if err != nil || (s.Type != gad.TypePointAltitude && s.Type != gad.TypePointAltitudeEllipsoid) {
			return fusion.TRP{}, geo.Geodetic{}, false
		}
		at = geo.Geodetic{Lat: s.Point.Lat, Lon: s.Point.Lon, H: s.Altitude}
		latStep, lonStep, altStep = gad.LatStep, gad.LonStep, 1
	}
	tr := fusion.NewTRP(id, frame, at, float64(t.UnambiguousVr)/100)
	// metres per degree at the TRP: WGS 84 meridian and prime vertical
	// radii of curvature, plus the height
	const a, e2 = 6378137.0, 6.69437999014e-3
	sl := math.Sin(at.Lat * deg)
	w := math.Sqrt(1 - e2*sl*sl)
	mN := (a*(1-e2)/(w*w*w) + at.H) * deg
	mE := (a/w + at.H) * math.Cos(at.Lat*deg) * deg
	se, sn := lonStep*mE, latStep*mN
	tr.PosVar = geo.Vec3{se*se/12 + sigH*sigH, sn*sn/12 + sigH*sigH, altStep*altStep/12 + sigV*sigV}
	return tr, at, true
}

// AreaToNsAP codes a target area for the SENSING REQUEST: a polygon as
// TS 23.032 octets, a circle as a reference point and a radius in 50 m
// steps (areaCoordinates-r19), an ellipse as its 72 point polygon reduced
// to 15 points; the altitude band in whole metres.
func AreaToNsAP(g models.GeographicArea, alt *models.SensingAltitudeRange) (nsap.Area, error) {
	var out nsap.Area
	switch {
	case g.Shape == models.ShapePolygon:
		pts := make([]gad.Point, len(g.PointList))
		for i, c := range g.PointList {
			pts[i] = gad.Point{Lat: c.Lat, Lon: c.Lon}
		}
		b, err := gad.EncodePolygon(pts)
		if err != nil {
			return out, err
		}
		out.Polygon = b
	case g.Shape == models.ShapePointUncertaintyCircle && g.Point != nil && g.Uncertainty != nil:
		r := int(math.Ceil(*g.Uncertainty / 50))
		out.Circle = &nsap.Circle{Reference: gad.EncodePoint(gad.Point{Lat: g.Point.Lat, Lon: g.Point.Lon}), Radius: max(1, min(r, 65535))}
	case g.Shape == models.ShapePointUncertaintyEllipse && g.Point != nil && g.UncertaintyEllipse != nil:
		// the circle around the ellipse (sensing a little more is allowed)
		r := int(math.Ceil(g.UncertaintyEllipse.SemiMajor / 50))
		out.Circle = &nsap.Circle{Reference: gad.EncodePoint(gad.Point{Lat: g.Point.Lat, Lon: g.Point.Lon}), Radius: max(1, min(r, 65535))}
	default:
		return out, area.ErrShape
	}
	if alt != nil {
		lo := 0.0
		if alt.MinAltitude != nil {
			lo = *alt.MinAltitude
		}
		out.Altitude = &nsap.AltitudeRange{Higher: int(math.Ceil(alt.MaxAltitude)), Lower: int(math.Floor(lo))}
	}
	return out, nil
}

// AreaFromNsAP turns a gNB supported area into a local area in frame.
func AreaFromNsAP(a nsap.Area, frame geo.Frame) (area.Area, error) {
	var g models.GeographicArea
	switch {
	case a.Polygon != nil:
		s, err := gad.Decode(a.Polygon)
		if err != nil || s.Type != gad.TypePolygon {
			return area.Area{}, area.ErrShape
		}
		g.Shape = models.ShapePolygon
		for _, p := range s.Polygon {
			g.PointList = append(g.PointList, models.GeographicalCoordinates{Lat: p.Lat, Lon: p.Lon})
		}
	case a.Circle != nil:
		s, err := gad.Decode(a.Circle.Reference)
		if err != nil {
			return area.Area{}, area.ErrShape
		}
		r := float64(a.Circle.Radius) * 50
		g = models.GeographicArea{Shape: models.ShapePointUncertaintyCircle, Point: &models.GeographicalCoordinates{Lat: s.Point.Lat, Lon: s.Point.Lon}, Uncertainty: &r}
	default:
		return area.Area{}, area.ErrShape
	}
	var alt *models.SensingAltitudeRange
	if h := a.Altitude; h != nil {
		lo := float64(h.Lower)
		alt = &models.SensingAltitudeRange{MaxAltitude: float64(h.Higher), MinAltitude: &lo}
	}
	return area.New(frame, g, alt, 0)
}

// Interval returns the largest NsAP reporting interval index not above d
// (ms120 .. ms2048), the smallest when d is below 120 ms.
func Interval(d time.Duration) int {
	best := 0
	for i, ms := range nsap.ReportingIntervals {
		if time.Duration(ms)*time.Millisecond <= d {
			best = i
		}
	}
	return best
}

// NTPToTime converts an RFC 5905 64 bit time stamp.
func NTPToTime(v uint64) time.Time {
	const unixToNTP = 2208988800
	sec := int64(v>>32) - unixToNTP
	frac := float64(v&0xffffffff) / (1 << 32)
	return time.Unix(sec, int64(frac*1e9)).UTC()
}

// TimeToNTP converts a time to RFC 5905 64 bit time.
func TimeToNTP(t time.Time) uint64 {
	const unixToNTP = 2208988800
	sec := uint64(t.Unix() + unixToNTP)
	frac := uint64(float64(t.Nanosecond()) / 1e9 * (1 << 32))
	return sec<<32 | frac
}
