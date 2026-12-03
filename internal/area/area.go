// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package area turns TS 29.572 GeographicArea shapes with a TS 29.571
// SensingAltitudeRange into 3D areas in a local frame: target sensing areas,
// authorized areas and gNB sensing areas (docs/senf-math.md 6.2).
package area

import (
	"errors"
	"fmt"
	"math"

	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/models"
)

// ErrShape is returned for shapes that cannot describe an area.
var ErrShape = errors.New("area: unsupported or malformed shape")

// circleSides is the number of sides of the polygon used for circles and
// ellipses in intersection tests (radial error below 0.1 %).
const circleSides = 72

// Area is a horizontal shape in a local East-North plane and an optional
// altitude band (heights above the WGS 84 ellipsoid, metres).
type Area struct {
	Frame  geo.Frame
	Poly   []geo.XY // polygon, or the polygon approximating a circle or ellipse
	exact  func(geo.XY) bool
	MinAlt float64
	MaxAlt float64 // +Inf when no band
}

// Origin returns the frame origin for a set of areas: the mean of their
// reference points, on the ellipsoid.
func Origin(areas []models.GeographicArea) (geo.Geodetic, error) {
	var lat, lon float64
	n := 0
	for _, a := range areas {
		pts := a.PointList
		if a.Point != nil {
			pts = []models.GeographicalCoordinates{*a.Point}
		}
		for _, p := range pts {
			lat += p.Lat
			lon += p.Lon
			n++
		}
	}
	if n == 0 {
		return geo.Geodetic{}, ErrShape
	}
	return geo.Geodetic{Lat: lat / float64(n), Lon: lon / float64(n)}, nil
}

// New builds an area in frame f. Supported shapes: POLYGON,
// POINT_UNCERTAINTY_CIRCLE (radius = uncertainty), POINT_UNCERTAINTY_ELLIPSE.
// alt may be nil. undulation is the geoid height N of the area: TS 23.137
// gives the altitude range relative to sea level, the TS 29.571 type uses
// the TS 29.572 altitude (above the ellipsoid); with N = 0 the values are
// taken as ellipsoidal heights.
func New(f geo.Frame, g models.GeographicArea, alt *models.SensingAltitudeRange, undulation float64) (Area, error) {
	a := Area{Frame: f, MinAlt: math.Inf(-1), MaxAlt: math.Inf(1)}
	xy := func(c models.GeographicalCoordinates) (geo.XY, error) {
		if c.Lat < -90 || c.Lat > 90 || c.Lon < -180 || c.Lon > 180 {
			return geo.XY{}, fmt.Errorf("%w: coordinates %+v", ErrShape, c)
		}
		e := f.GeodeticToENU(geo.Geodetic{Lat: c.Lat, Lon: c.Lon})
		return geo.XY{e[0], e[1]}, nil
	}
	switch g.Shape {
	case models.ShapePolygon:
		if len(g.PointList) < 3 || len(g.PointList) > 15 {
			return a, fmt.Errorf("%w: polygon with %d points", ErrShape, len(g.PointList))
		}
		for _, c := range g.PointList {
			p, err := xy(c)
			if err != nil {
				return a, err
			}
			a.Poly = append(a.Poly, p)
		}
		poly := a.Poly
		a.exact = func(p geo.XY) bool { return geo.Inside(poly, p) }
	case models.ShapePointUncertaintyCircle, models.ShapePointUncertaintyEllipse:
		if g.Point == nil {
			return a, fmt.Errorf("%w: no point", ErrShape)
		}
		c, err := xy(*g.Point)
		if err != nil {
			return a, err
		}
		var r1, r2, bearing float64
		switch {
		case g.Shape == models.ShapePointUncertaintyCircle && g.Uncertainty != nil:
			r1, r2 = *g.Uncertainty, *g.Uncertainty
		case g.Shape == models.ShapePointUncertaintyEllipse && g.UncertaintyEllipse != nil:
			e := g.UncertaintyEllipse
			r1, r2, bearing = e.SemiMajor, e.SemiMinor, float64(e.OrientationMajor)*math.Pi/180
		default:
			return a, fmt.Errorf("%w: no uncertainty", ErrShape)
		}
		if !(r1 > 0 && r2 > 0) {
			return a, fmt.Errorf("%w: zero radius", ErrShape)
		}
		// major axis direction, clockwise from North, in (E, N)
		ux, uy := math.Sin(bearing), math.Cos(bearing)
		for k := 0; k < circleSides; k++ {
			t := 2 * math.Pi * float64(k) / circleSides
			p, q := r1*math.Cos(t), r2*math.Sin(t)
			a.Poly = append(a.Poly, geo.XY{c[0] + p*ux + q*uy, c[1] + p*uy - q*ux})
		}
		a.exact = func(p geo.XY) bool {
			dx, dy := p[0]-c[0], p[1]-c[1]
			s, t := dx*ux+dy*uy, dx*uy-dy*ux
			return (s*s)/(r1*r1)+(t*t)/(r2*r2) <= 1
		}
	default:
		return a, fmt.Errorf("%w: %s", ErrShape, g.Shape)
	}
	if alt != nil {
		a.MaxAlt = alt.MaxAltitude + undulation
		a.MinAlt = undulation
		if alt.MinAltitude != nil {
			a.MinAlt = *alt.MinAltitude + undulation
		}
		if a.MinAlt > a.MaxAlt {
			return a, fmt.Errorf("%w: minAltitude above maxAltitude", ErrShape)
		}
	}
	return a, nil
}

// ContainsENU reports whether a frame position is inside the area: inside
// the shape and, when there is a band, its ellipsoidal height within it.
func (a Area) ContainsENU(e geo.Vec3) bool {
	if !a.exact(geo.XY{e[0], e[1]}) {
		return false
	}
	if math.IsInf(a.MinAlt, -1) && math.IsInf(a.MaxAlt, 1) {
		return true
	}
	h := a.Frame.ENUToGeodetic(e).H
	return h >= a.MinAlt && h <= a.MaxAlt
}

// HorizontallyContainsENU ignores the altitude band.
func (a Area) HorizontallyContainsENU(e geo.Vec3) bool { return a.exact(geo.XY{e[0], e[1]}) }

// InBand reports whether an ellipsoidal height is inside the band.
func (a Area) InBand(h float64) bool { return h >= a.MinAlt && h <= a.MaxAlt }

// Intersects reports whether two areas in the same frame overlap
// horizontally and in altitude.
func (a Area) Intersects(b Area) bool {
	if a.MaxAlt < b.MinAlt || b.MaxAlt < a.MinAlt {
		return false
	}
	return geo.PolygonsIntersect(a.Poly, b.Poly)
}

// Within reports whether a lies inside b horizontally and in altitude.
func (a Area) Within(b Area) bool {
	if a.MinAlt < b.MinAlt || a.MaxAlt > b.MaxAlt {
		return false
	}
	return geo.PolygonInside(a.Poly, b.Poly)
}

// Reframe returns the same area in another frame (the shape is rebuilt
// from geodetic vertices).
func (a Area) Reframe(f geo.Frame) Area {
	b := a
	b.Frame = f
	b.Poly = make([]geo.XY, len(a.Poly))
	for i, p := range a.Poly {
		e := f.ToENU(a.Frame.FromENU(geo.Vec3{p[0], p[1], 0}))
		b.Poly[i] = geo.XY{e[0], e[1]}
	}
	poly := b.Poly
	b.exact = func(p geo.XY) bool { return geo.Inside(poly, p) }
	return b
}
