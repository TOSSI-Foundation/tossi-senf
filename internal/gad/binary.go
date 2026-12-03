// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package gad codes the TS 23.032 universal geographical area description:
// the binary shapes (clause 7) and velocities (clause 8) used inside NsAP,
// and the quantization rules shared with the JSON forms (docs/senf-math.md
// clause 2).
package gad

import (
	"errors"
	"fmt"
	"math"
)

// Shape types, TS 23.032 table 2a.
const (
	TypePoint                  = 0  // 0000
	TypePointCircle            = 1  // 0001
	TypePointEllipse           = 3  // 0011
	TypePolygon                = 5  // 0101
	TypePointAltitude          = 8  // 1000
	TypePointAltitudeEllipsoid = 9  // 1001
	TypeEllipsoidArc           = 10 // 1010
	maxPolygonPoints           = 15
	minPolygonPoints           = 3
	latScale                   = 1 << 23
	lonScale                   = 1 << 24
	maxUncertaintyCode         = 127
	horizontalC, horizontalX   = 10.0, 0.1
	verticalC, verticalX       = 45.0, 0.025
)

// Point is a WGS 84 latitude and longitude in degrees.
type Point struct{ Lat, Lon float64 }

// Shape is a decoded geographical description. Fields not carried by the
// shape type are zero.
type Shape struct {
	Type      int
	Point     Point   // origin, or the first polygon point
	Polygon   []Point // polygon points
	Altitude  float64 // metres, negative for depth
	SemiMajor float64 // metres (uncertainty code centre value)
	SemiMinor float64
	Radius    float64 // circle uncertainty
	// Orientation of the major axis, degrees clockwise from North.
	Orientation float64
	UncAltitude float64 // metres
	Confidence  int     // percent, 0 = no information
	// The raw uncertainty codes, so a decode then encode keeps them.
	KMajor, KMinor, KRadius, KAltitude int
}

// ErrShape is returned for malformed or unsupported descriptions.
var ErrShape = errors.New("gad: malformed or unsupported shape")

// LatCode returns the 24 bit latitude field (sign bit and N) of TS 23.032
// 6.1: N <= 2^23 |X| / 90 < N + 1, N = 2^23 - 1 also covering 90 degrees.
func LatCode(lat float64) uint32 {
	n := uint32(math.Floor(math.Abs(lat) / 90 * latScale))
	if n > latScale-1 {
		n = latScale - 1
	}
	if lat < 0 {
		n |= 1 << 23
	}
	return n
}

// LonCode returns the 24 bit two's complement longitude field of TS 23.032
// 6.1: N <= 2^24 X / 360 < N + 1, X in [-180, 180).
func LonCode(lon float64) uint32 {
	lon = math.Mod(lon+180, 360)
	if lon < 0 {
		lon += 360
	}
	lon -= 180
	n := int32(math.Floor(lon / 360 * lonScale))
	if n > lonScale/2-1 {
		n = lonScale/2 - 1
	}
	return uint32(n) & 0xffffff
}

// LatFromCode returns the centre of the latitude cell of a code.
func LatFromCode(c uint32) float64 {
	n := float64(c & (latScale - 1))
	v := (n + 0.5) * 90 / latScale
	if n == latScale-1 {
		v = math.Min(v, 90)
	}
	if c&(1<<23) != 0 {
		v = -v
	}
	return v
}

// LonFromCode returns the centre of the longitude cell of a code.
func LonFromCode(c uint32) float64 {
	n := int32(c<<8) >> 8 // sign extend 24 bits
	return (float64(n) + 0.5) * 360 / lonScale
}

// UncertaintyCode returns the smallest K with C((1+x)^K - 1) >= r, the
// horizontal code of TS 23.032 6.2 (C = 10, x = 0.1). Values above the
// largest code give 127.
func UncertaintyCode(r float64) int { return code(r, horizontalC, horizontalX) }

// AltitudeUncertaintyCode is the vertical code of TS 23.032 6.4 (C = 45,
// x = 0.025).
func AltitudeUncertaintyCode(r float64) int { return code(r, verticalC, verticalX) }

// Uncertainty returns the horizontal uncertainty in metres of code k.
func Uncertainty(k int) float64 { return value(k, horizontalC, horizontalX) }

// AltitudeUncertainty returns the vertical uncertainty in metres of code k.
func AltitudeUncertainty(k int) float64 { return value(k, verticalC, verticalX) }

func value(k int, c, x float64) float64 { return c * (math.Pow(1+x, float64(k)) - 1) }

func code(r, c, x float64) int {
	if !(r > 0) {
		return 0
	}
	k := int(math.Ceil(math.Log(r/c+1) / math.Log(1+x)))
	// guard against rounding in the logarithms
	for k > 0 && value(k-1, c, x) >= r {
		k--
	}
	for k < maxUncertaintyCode && value(k, c, x) < r {
		k++
	}
	if k > maxUncertaintyCode {
		k = maxUncertaintyCode
	}
	return k
}

// AltitudeCode returns the direction bit (true = depth) and the 15 bit
// altitude field of TS 23.032 6.3: N <= |a| < N + 1, saturating.
func AltitudeCode(a float64) (depth bool, n uint16) {
	depth = a < 0
	v := math.Floor(math.Abs(a))
	if v > 1<<15-1 {
		v = 1<<15 - 1
	}
	return depth, uint16(v)
}

func put24(b []byte, v uint32) { b[0], b[1], b[2] = byte(v>>16), byte(v>>8), byte(v) }

func get24(b []byte) uint32 { return uint32(b[0])<<16 | uint32(b[1])<<8 | uint32(b[2]) }

func putPoint(b []byte, p Point) {
	put24(b[0:3], LatCode(p.Lat))
	put24(b[3:6], LonCode(p.Lon))
}

func getPoint(b []byte) Point {
	return Point{Lat: LatFromCode(get24(b[0:3])), Lon: LonFromCode(get24(b[3:6]))}
}

// EncodePoint codes an ellipsoid point (7.3.1).
func EncodePoint(p Point) []byte {
	b := make([]byte, 7)
	b[0] = TypePoint << 4
	putPoint(b[1:], p)
	return b
}

// EncodePolygon codes a polygon of 3 to 15 points (7.3.4).
func EncodePolygon(pts []Point) ([]byte, error) {
	if len(pts) < minPolygonPoints || len(pts) > maxPolygonPoints {
		return nil, fmt.Errorf("gad: polygon with %d points, want 3 to 15", len(pts))
	}
	b := make([]byte, 1+6*len(pts))
	b[0] = TypePolygon<<4 | byte(len(pts))
	for i, p := range pts {
		putPoint(b[1+6*i:], p)
	}
	return b, nil
}

// EncodePointAltitude codes an ellipsoid point with altitude (7.3.5).
func EncodePointAltitude(p Point, alt float64) []byte {
	b := make([]byte, 9)
	b[0] = TypePointAltitude << 4
	putPoint(b[1:], p)
	putAltitude(b[7:9], alt)
	return b
}

func putAltitude(b []byte, alt float64) {
	depth, n := AltitudeCode(alt)
	b[0], b[1] = byte(n>>8), byte(n)
	if depth {
		b[0] |= 0x80
	}
}

// Ellipsoid holds the uncertainty of an ellipsoid point with altitude and
// uncertainty ellipsoid, in metres and degrees.
type Ellipsoid struct {
	SemiMajor, SemiMinor float64
	Orientation          float64 // degrees clockwise from North, [0, 180)
	Vertical             float64
	Confidence           int // percent, 0 = no information
}

// OrientationCode returns the orientation octet: the angle of the major
// axis in whole degrees clockwise from North, 0..179 (TS 23.032 v18.3.0
// figures 6a and 9: "angle in degrees between the major axis and north,
// values of 180 and above are not used"). A is folded into [0, 180).
// Wireshark 3.6 shows this octet doubled (an older 2 degree coding); the
// current specification is followed here.
func OrientationCode(a float64) byte {
	a = math.Mod(a, 180)
	if a < 0 {
		a += 180
	}
	n := int(math.Floor(a))
	if n > 179 {
		n = 179
	}
	return byte(n)
}

// EncodePointAltitudeEllipsoid codes 7.3.6.
func EncodePointAltitudeEllipsoid(p Point, alt float64, e Ellipsoid) ([]byte, error) {
	if e.Confidence < 0 || e.Confidence > 100 {
		return nil, fmt.Errorf("gad: confidence %d", e.Confidence)
	}
	b := make([]byte, 14)
	b[0] = TypePointAltitudeEllipsoid << 4
	putPoint(b[1:], p)
	putAltitude(b[7:9], alt)
	b[9] = byte(UncertaintyCode(e.SemiMajor))
	b[10] = byte(UncertaintyCode(e.SemiMinor))
	b[11] = OrientationCode(e.Orientation)
	b[12] = byte(AltitudeUncertaintyCode(e.Vertical))
	b[13] = byte(e.Confidence)
	return b, nil
}

// Decode reads the shapes the SenF handles: point, point with uncertainty
// circle or ellipse, polygon, point with altitude, point with altitude and
// uncertainty ellipsoid.
func Decode(b []byte) (Shape, error) {
	if len(b) < 1 {
		return Shape{}, ErrShape
	}
	s := Shape{Type: int(b[0] >> 4)}
	need := map[int]int{
		TypePoint: 7, TypePointCircle: 8, TypePointEllipse: 11,
		TypePointAltitude: 9, TypePointAltitudeEllipsoid: 14,
	}
	switch s.Type {
	case TypePolygon:
		n := int(b[0] & 0x0f)
		if n < minPolygonPoints || len(b) != 1+6*n {
			return Shape{}, ErrShape
		}
		for i := 0; i < n; i++ {
			s.Polygon = append(s.Polygon, getPoint(b[1+6*i:]))
		}
		s.Point = s.Polygon[0]
		return s, nil
	case TypePoint, TypePointCircle, TypePointEllipse, TypePointAltitude, TypePointAltitudeEllipsoid:
		if len(b) != need[s.Type] {
			return Shape{}, ErrShape
		}
	default:
		return Shape{}, ErrShape
	}
	s.Point = getPoint(b[1:])
	switch s.Type {
	case TypePointCircle:
		s.KRadius = int(b[7] & 0x7f)
		s.Radius = Uncertainty(s.KRadius)
	case TypePointEllipse:
		s.KMajor, s.KMinor = int(b[7]&0x7f), int(b[8]&0x7f)
		s.SemiMajor, s.SemiMinor = Uncertainty(s.KMajor), Uncertainty(s.KMinor)
		s.Orientation = orientation(b[9])
		s.Confidence = confidence(b[10])
	case TypePointAltitude, TypePointAltitudeEllipsoid:
		n := float64(uint16(b[7]&0x7f)<<8 | uint16(b[8]))
		s.Altitude = n
		if b[7]&0x80 != 0 {
			s.Altitude = -n
		}
		if s.Type == TypePointAltitudeEllipsoid {
			s.KMajor, s.KMinor, s.KAltitude = int(b[9]&0x7f), int(b[10]&0x7f), int(b[12]&0x7f)
			s.SemiMajor, s.SemiMinor = Uncertainty(s.KMajor), Uncertainty(s.KMinor)
			s.Orientation = orientation(b[11])
			s.UncAltitude = AltitudeUncertainty(s.KAltitude)
			s.Confidence = confidence(b[13])
		}
	}
	return s, nil
}

// orientation reads the orientation octet; values 180 and above are not
// used and are read modulo 180.
func orientation(b byte) float64 { return float64(int(b) % 180) }

// confidence maps the 7 bit code; 0 and 101..127 mean no information
// (TS 23.032 6.5).
func confidence(b byte) int {
	k := int(b & 0x7f)
	if k > 100 {
		return 0
	}
	return k
}

// Velocity types, TS 23.032 table 3.
const (
	VelHorizontal            = 0
	VelHorizontalVertical    = 1
	VelHorizontalUncertainty = 2
	VelBothUncertainty       = 3
)

// Velocity is a decoded TS 23.032 velocity: speeds in km/h, bearing in
// degrees clockwise from North, vertical positive up.
type Velocity struct {
	Type                 int
	HSpeed, Bearing      float64
	VSpeed               float64 // signed, up positive
	HUncertainty         float64 // km/h, -1 if not specified
	VUncertainty         float64 // km/h, -1 if not specified
	HasVertical, HasUnct bool
}

// speedCode rounds to the nearest km/h (8.7, 8.9), saturating at max.
func speedCode(v float64, maxCode int) int {
	n := int(math.Floor(math.Abs(v) + 0.5))
	if n > maxCode {
		n = maxCode
	}
	return n
}

func uncCode(u float64) byte {
	if u < 0 {
		return 255
	}
	n := int(math.Ceil(u))
	if n > 254 {
		n = 254
	}
	return byte(n)
}

// EncodeVelocity codes an ENU velocity in m/s as TS 23.032 clause 8. With
// hUnc/vUnc (m/s, negative = not given) it uses the uncertainty types.
// withVertical selects the types with vertical speed.
func EncodeVelocity(vE, vN, vU float64, withVertical bool, hUnc, vUnc float64, withUnc bool) []byte {
	hs := 3.6 * math.Hypot(vE, vN)
	bearing := math.Atan2(vE, vN) * 180 / math.Pi
	if bearing < 0 {
		bearing += 360
	}
	bn := int(math.Floor(bearing))
	if bn > 359 {
		bn = 359
	}
	h := speedCode(hs, 1<<16-1)
	typ := VelHorizontal
	switch {
	case withVertical && withUnc:
		typ = VelBothUncertainty
	case withVertical:
		typ = VelHorizontalVertical
	case withUnc:
		typ = VelHorizontalUncertainty
	}
	b := []byte{byte(typ<<4) | byte(bn>>8)&0x01, byte(bn), byte(h >> 8), byte(h)}
	if withVertical {
		if vU < 0 {
			b[0] |= 0x02 // D: downward
		}
		b = append(b, byte(speedCode(3.6*vU, 255)))
	}
	if withUnc {
		hu := -1.0
		if hUnc >= 0 {
			hu = 3.6 * hUnc
		}
		b = append(b, uncCode(hu))
		if withVertical {
			vu := -1.0
			if vUnc >= 0 {
				vu = 3.6 * vUnc
			}
			b = append(b, uncCode(vu))
		}
	}
	return b
}

// DecodeVelocity reads a TS 23.032 velocity.
func DecodeVelocity(b []byte) (Velocity, error) {
	if len(b) < 4 {
		return Velocity{}, ErrShape
	}
	v := Velocity{Type: int(b[0] >> 4), HUncertainty: -1, VUncertainty: -1}
	want := map[int]int{VelHorizontal: 4, VelHorizontalVertical: 5, VelHorizontalUncertainty: 5, VelBothUncertainty: 7}
	n, ok := want[v.Type]
	if !ok || len(b) != n {
		return Velocity{}, ErrShape
	}
	v.Bearing = float64(int(b[0]&0x01)<<8 | int(b[1]))
	v.HSpeed = float64(int(b[2])<<8 | int(b[3]))
	v.HasVertical = v.Type == VelHorizontalVertical || v.Type == VelBothUncertainty
	v.HasUnct = v.Type == VelHorizontalUncertainty || v.Type == VelBothUncertainty
	i := 4
	if v.HasVertical {
		v.VSpeed = float64(b[i])
		if b[0]&0x02 != 0 {
			v.VSpeed = -v.VSpeed
		}
		i++
	}
	if v.HasUnct {
		if b[i] != 255 {
			v.HUncertainty = float64(b[i])
		}
		i++
		if v.HasVertical {
			if b[i] != 255 {
				v.VUncertainty = float64(b[i])
			}
		}
	}
	return v, nil
}

// High accuracy point and altitude (TS 23.032 6.1a, 6.3a), as carried by
// the integers of TS 38.455 9.2.49 NG-RAN High Accuracy Access Point
// Position: latitude N = floor(X 2^31 / 90), longitude N = floor(X 2^31 /
// 180) (both 32 bit two's complement; the poles and 180 degrees east take
// the last value), altitude a = N 2^-7 m in -64000..1280000 (-500 m to
// 10000 m; encoded to the nearest step).

// HALatCode returns the high accuracy latitude number of lat, degrees.
func HALatCode(lat float64) int32 { return clamp32(math.Floor(lat * (1 << 31) / 90)) }

// HALonCode returns the high accuracy longitude number of lon, degrees.
func HALonCode(lon float64) int32 { return clamp32(math.Floor(lon * (1 << 31) / 180)) }

// HAAltCode returns the high accuracy altitude number of alt, metres.
func HAAltCode(alt float64) int32 {
	return int32(math.Max(-64000, math.Min(1280000, math.Round(alt*128))))
}

// HALat decodes a high accuracy latitude number to the centre of its step
// (the encoding floors), as LatFromCode does.
func HALat(n int32) float64 { return (float64(n) + 0.5) * 90 / (1 << 31) }

// HALon decodes a high accuracy longitude number to the centre of its step.
func HALon(n int32) float64 { return (float64(n) + 0.5) * 180 / (1 << 31) }

// Steps of the codes, for the quantization variance step^2/12: latitude and
// longitude in degrees, altitude in metres.
const (
	LatStep   = 90.0 / latScale
	LonStep   = 360.0 / lonScale
	HALatStep = 90.0 / (1 << 31)
	HALonStep = 180.0 / (1 << 31)
	HAAltStep = 1.0 / 128
)

// HAAlt decodes a high accuracy altitude number.
func HAAlt(n int32) float64 { return float64(n) / 128 }

// HAUncertainty is the high accuracy uncertainty of code k, metres
// (TS 23.032 6.2a: C = 0.3, x = 0.02).
func HAUncertainty(k int) float64 { return 0.3 * (math.Pow(1.02, float64(k)) - 1) }

// HAUncertaintyCode is the smallest code whose uncertainty is at least r.
func HAUncertaintyCode(r float64) int {
	k := 0
	for k < 255 && HAUncertainty(k) < r {
		k++
	}
	return k
}

func clamp32(v float64) int32 {
	return int32(math.Max(math.MinInt32, math.Min(math.MaxInt32, v)))
}
