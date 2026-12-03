// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package area

import (
	"math"
	"testing"

	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/models"
)

var origin = geo.Geodetic{Lat: 48.1, Lon: 11.6}

func f64(v float64) *float64 { return &v }

// a square of about 1 km around the origin
func square() models.GeographicArea {
	d := 0.0045
	return models.GeographicArea{Shape: models.ShapePolygon, PointList: []models.GeographicalCoordinates{
		{Lat: origin.Lat - d, Lon: origin.Lon - d},
		{Lat: origin.Lat - d, Lon: origin.Lon + d},
		{Lat: origin.Lat + d, Lon: origin.Lon + d},
		{Lat: origin.Lat + d, Lon: origin.Lon - d},
	}}
}

func TestPolygonWithBand(t *testing.T) {
	f := geo.NewFrame(origin)
	a, err := New(f, square(), &models.SensingAltitudeRange{MaxAltitude: 300, MinAltitude: f64(25)}, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		e    geo.Vec3
		want bool
	}{{geo.Vec3{0, 0, 100}, true}, {geo.Vec3{0, 0, 10}, false}, {geo.Vec3{0, 0, 400}, false}, {geo.Vec3{600, 0, 100}, false}} {
		if a.ContainsENU(c.e) != c.want {
			t.Fatalf("%v: %v", c.e, !c.want)
		}
	}
}

func TestEllipseOrientation(t *testing.T) {
	f := geo.NewFrame(origin)
	// 400 m by 50 m, major axis towards the East (90 degrees clockwise from North)
	g := models.GeographicArea{
		Shape: models.ShapePointUncertaintyEllipse, Point: &models.GeographicalCoordinates{Lat: origin.Lat, Lon: origin.Lon},
		UncertaintyEllipse: &models.UncertaintyEllipse{SemiMajor: 400, SemiMinor: 50, OrientationMajor: 90},
	}
	a, err := New(f, g, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !a.ContainsENU(geo.Vec3{390, 0, 0}) || a.ContainsENU(geo.Vec3{0, 390, 0}) || !a.ContainsENU(geo.Vec3{0, 45, 0}) {
		t.Fatal("ellipse orientation")
	}
	// the approximating polygon agrees with the exact test away from the edge
	for x := -380.0; x <= 380; x += 20 {
		if !geo.Inside(a.Poly, geo.XY{x, 0}) {
			t.Fatalf("polygon misses %g", x)
		}
	}
}

func TestRejects(t *testing.T) {
	f := geo.NewFrame(origin)
	bad := []models.GeographicArea{
		{Shape: models.ShapePoint, Point: &models.GeographicalCoordinates{}},
		{Shape: models.ShapePolygon, PointList: make([]models.GeographicalCoordinates, 2)},
		{Shape: models.ShapePointUncertaintyCircle, Point: &models.GeographicalCoordinates{}},
		{Shape: models.ShapePointUncertaintyCircle, Point: &models.GeographicalCoordinates{Lat: 91}, Uncertainty: f64(10)},
	}
	for i, g := range bad {
		if _, err := New(f, g, nil, 0); err == nil {
			t.Fatalf("%d accepted", i)
		}
	}
	if _, err := New(f, square(), &models.SensingAltitudeRange{MaxAltitude: 10, MinAltitude: f64(20)}, 0); err == nil {
		t.Fatal("inverted band accepted")
	}
}

func TestRelations(t *testing.T) {
	f := geo.NewFrame(origin)
	must := func(a Area, err error) Area {
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	big := must(New(f, square(), nil, 0))
	c := models.GeographicArea{Shape: models.ShapePointUncertaintyCircle, Point: &models.GeographicalCoordinates{Lat: origin.Lat, Lon: origin.Lon}, Uncertainty: f64(100)}
	small := must(New(f, c, nil, 0))
	far := c
	far.Point = &models.GeographicalCoordinates{Lat: origin.Lat + 0.1, Lon: origin.Lon}
	away := must(New(f, far, nil, 0))
	if !small.Within(big) || big.Within(small) || !big.Intersects(small) || big.Intersects(away) {
		t.Fatal("relations")
	}
	// reframing keeps the shape
	g := geo.NewFrame(geo.Geodetic{Lat: 48.2, Lon: 11.7})
	r := big.Reframe(g)
	p := g.ToENU(f.FromENU(geo.Vec3{100, 100, 0}))
	if !geo.Inside(r.Poly, geo.XY{p[0], p[1]}) || math.IsNaN(r.Poly[0][0]) {
		t.Fatal("reframe")
	}
}
