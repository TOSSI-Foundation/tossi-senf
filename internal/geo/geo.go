// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package geo converts between WGS 84 geodetic coordinates, ECEF and local
// East-North-Up frames, and between direction vectors and the angles the
// gNB reports. Formulas and sources: docs/senf-math.md clause 1.
package geo

import "math"

// WGS 84 ellipsoid (EPSG 7030).
const (
	A            = 6378137.0
	InvF         = 298.257223563
	F            = 1 / InvF
	B            = A * (1 - F)
	E2           = 2*F - F*F     // first eccentricity squared
	Ep2          = E2 / (1 - E2) // second eccentricity squared
	SpeedOfLight = 299792458.0   // m/s, exact
	deg          = math.Pi / 180
)

// Vec3 is a Cartesian vector in metres (ECEF or ENU, depending on use).
type Vec3 [3]float64

// Add returns a+b.
func (a Vec3) Add(b Vec3) Vec3 { return Vec3{a[0] + b[0], a[1] + b[1], a[2] + b[2]} }

// Sub returns a-b.
func (a Vec3) Sub(b Vec3) Vec3 { return Vec3{a[0] - b[0], a[1] - b[1], a[2] - b[2]} }

// Scale returns k*a.
func (a Vec3) Scale(k float64) Vec3 { return Vec3{k * a[0], k * a[1], k * a[2]} }

// Dot returns a'b.
func (a Vec3) Dot(b Vec3) float64 { return a[0]*b[0] + a[1]*b[1] + a[2]*b[2] }

// Norm returns |a|.
func (a Vec3) Norm() float64 { return math.Sqrt(a.Dot(a)) }

// Geodetic is a WGS 84 position: latitude and longitude in degrees,
// ellipsoidal height in metres.
type Geodetic struct {
	Lat, Lon, H float64
}

// ToECEF converts geodetic to ECEF (EPSG method 9602).
func (g Geodetic) ToECEF() Vec3 {
	phi, lam := g.Lat*deg, g.Lon*deg
	sp, cp := math.Sincos(phi)
	sl, cl := math.Sincos(lam)
	nu := A / math.Sqrt(1-E2*sp*sp)
	return Vec3{(nu + g.H) * cp * cl, (nu + g.H) * cp * sl, ((1-E2)*nu + g.H) * sp}
}

// FromECEF converts ECEF to geodetic with Bowring's formula and one
// refinement (docs/senf-math.md 1.3).
func FromECEF(x Vec3) Geodetic {
	p := math.Hypot(x[0], x[1])
	lam := math.Atan2(x[1], x[0])
	// parametric latitude, first guess from the point itself
	q := math.Atan2(x[2]*A, p*B)
	var phi float64
	for i := 0; i < 2; i++ {
		sq, cq := math.Sincos(q)
		phi = math.Atan2(x[2]+Ep2*B*sq*sq*sq, p-E2*A*cq*cq*cq)
		sp, cp := math.Sincos(phi)
		q = math.Atan2((1-F)*sp, cp)
	}
	sp, cp := math.Sincos(phi)
	h := p*cp + x[2]*sp - A*math.Sqrt(1-E2*sp*sp)
	return Geodetic{Lat: phi / deg, Lon: lam / deg, H: h}
}

// Frame is a local East-North-Up frame with its origin on a geodetic
// point (EPSG method 9836).
type Frame struct {
	Origin Geodetic
	o      Vec3
	r      [3][3]float64 // ECEF difference to ENU
}

// NewFrame returns the ENU frame at origin.
func NewFrame(origin Geodetic) Frame {
	sp, cp := math.Sincos(origin.Lat * deg)
	sl, cl := math.Sincos(origin.Lon * deg)
	return Frame{
		Origin: origin,
		o:      origin.ToECEF(),
		r: [3][3]float64{
			{-sl, cl, 0},
			{-sp * cl, -sp * sl, cp},
			{cp * cl, cp * sl, sp},
		},
	}
}

// ToENU converts an ECEF position to the frame.
func (f Frame) ToENU(x Vec3) Vec3 { return f.Rotate(x.Sub(f.o)) }

// FromENU converts a frame position to ECEF.
func (f Frame) FromENU(e Vec3) Vec3 { return f.Unrotate(e).Add(f.o) }

// Rotate turns an ECEF direction (or velocity) into ENU components.
func (f Frame) Rotate(d Vec3) Vec3 {
	var e Vec3
	for i := 0; i < 3; i++ {
		e[i] = f.r[i][0]*d[0] + f.r[i][1]*d[1] + f.r[i][2]*d[2]
	}
	return e
}

// Unrotate turns ENU components into an ECEF direction.
func (f Frame) Unrotate(e Vec3) Vec3 {
	var d Vec3
	for i := 0; i < 3; i++ {
		d[i] = f.r[0][i]*e[0] + f.r[1][i]*e[1] + f.r[2][i]*e[2]
	}
	return d
}

// GeodeticToENU converts a geodetic position to the frame.
func (f Frame) GeodeticToENU(g Geodetic) Vec3 { return f.ToENU(g.ToECEF()) }

// ENUToGeodetic converts a frame position to geodetic.
func (f Frame) ENUToGeodetic(e Vec3) Geodetic { return FromECEF(f.FromENU(e)) }

// Direction returns the ENU unit vector for an azimuth measured counter
// clockwise from geographic North and a zenith angle measured from the
// local vertical, both in radians (TS 38.455 GCS convention,
// docs/senf-math.md 1.5).
func Direction(az, zen float64) Vec3 {
	sa, ca := math.Sincos(az)
	sz, cz := math.Sincos(zen)
	return Vec3{-sz * sa, sz * ca, cz}
}

// DirectionDerivatives returns du/daz and du/dzen (docs/senf-math.md 4.1).
func DirectionDerivatives(az, zen float64) (dAz, dZen Vec3) {
	sa, ca := math.Sincos(az)
	sz, cz := math.Sincos(zen)
	return Vec3{-sz * ca, -sz * sa, 0}, Vec3{-cz * sa, cz * ca, -sz}
}

// Angles returns the azimuth (counter clockwise from North, [0, 2pi)) and
// zenith ([0, pi]) of an ENU vector, and its length. A zero vector gives
// zeros.
func Angles(d Vec3) (az, zen, r float64) {
	r = d.Norm()
	if r == 0 {
		return 0, 0, 0
	}
	// atan2 keeps full precision near the zenith and nadir, where acos
	// of d_U/r does not (docs/senf-math.md 1.5).
	zen = math.Atan2(math.Hypot(d[0], d[1]), d[2])
	az = math.Atan2(-d[0], d[1])
	if az < 0 {
		az += 2 * math.Pi
	}
	return az, zen, r
}

// Orientation is an antenna LCS orientation (TS 38.901 7.1.3): bearing
// alpha, downtilt beta, slant gamma, in radians.
type Orientation struct {
	Bearing, Downtilt, Slant float64
}

// Matrix returns R = Rz(alpha) Ry(beta) Rx(gamma), which takes LCS
// coordinates to GCS coordinates.
func (o Orientation) Matrix() [3][3]float64 {
	sa, ca := math.Sincos(o.Bearing)
	sb, cb := math.Sincos(o.Downtilt)
	sg, cg := math.Sincos(o.Slant)
	return [3][3]float64{
		{ca * cb, ca*sb*sg - sa*cg, ca*sb*cg + sa*sg},
		{sa * cb, sa*sb*sg + ca*cg, sa*sb*cg - ca*sg},
		{-sb, cb * sg, cb * cg},
	}
}

// LCSToENU converts a direction given in the LCS of an antenna (azimuth
// counter clockwise from the LCS x axis, zenith from the LCS z axis, the
// 38.901 spherical form) to an ENU unit vector. The GCS of the
// orientation angles has x towards geographic North, y towards West and z
// up, as for the TS 38.455 LCS to GCS translation (docs/senf-math.md 1.6).
func (o Orientation) LCSToENU(az, zen float64) Vec3 {
	sa, ca := math.Sincos(az)
	sz, cz := math.Sincos(zen)
	l := Vec3{sz * ca, sz * sa, cz}
	r := o.Matrix()
	var g Vec3
	for i := 0; i < 3; i++ {
		g[i] = r[i][0]*l[0] + r[i][1]*l[1] + r[i][2]*l[2]
	}
	// GCS (North, West, Up) to ENU
	return Vec3{-g[1], g[0], g[2]}
}

// Wrap returns d moved by a multiple of period into [-period/2, period/2),
// used for aliased radial velocities (docs/senf-math.md 3.3).
func Wrap(d, period float64) float64 {
	r := math.Mod(d+period/2, period)
	if r < 0 {
		r += period
	}
	return r - period/2
}
