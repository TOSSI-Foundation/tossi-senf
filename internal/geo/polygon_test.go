// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package geo

import (
	"math"
	"testing"

	"github.com/TOSSI-Foundation/tossi-senf/internal/testvec"
)

func TestInsideAgainstMatplotlib(t *testing.T) {
	var cases []struct {
		Polygon []XY   `json:"polygon"`
		Points  []XY   `json:"points"`
		Inside  []bool `json:"inside"`
	}
	testvec.Load(t, "polygon", &cases)
	n := 0
	for i, c := range cases {
		for j, p := range c.Points {
			if Inside(c.Polygon, p) != c.Inside[j] {
				t.Fatalf("case %d point %d %v: inside %v, matplotlib %v", i, j, p, !c.Inside[j], c.Inside[j])
			}
			n++
		}
	}
	t.Logf("%d points agree with matplotlib", n)
}

func TestPolygonRelations(t *testing.T) {
	sq := func(x0, y0, s float64) []XY { return []XY{{x0, y0}, {x0 + s, y0}, {x0 + s, y0 + s}, {x0, y0 + s}} }
	big, small, far, overlap := sq(0, 0, 100), sq(10, 10, 20), sq(500, 500, 10), sq(90, 90, 50)
	if !PolygonInside(small, big) || PolygonInside(big, small) || PolygonInside(overlap, big) {
		t.Fatal("containment")
	}
	if !PolygonsIntersect(big, small) || !PolygonsIntersect(big, overlap) || PolygonsIntersect(big, far) {
		t.Fatal("intersection")
	}
	// concave: an L shape does not contain a square across its notch
	l := []XY{{0, 0}, {100, 0}, {100, 40}, {40, 40}, {40, 100}, {0, 100}}
	if PolygonInside(sq(30, 30, 40), l) {
		t.Fatal("square across the notch of an L")
	}
	if !SegmentsIntersect(XY{0, 0}, XY{10, 0}, XY{10, 0}, XY{10, 10}) {
		t.Fatal("touching segments")
	}
}

// an area exactly equal to the authorized one is inside it; one a little bigger is not (2026-11-28)
func TestAPolygonIsInsideItselfButNotInsideASmallerOne(t *testing.T) {
	circle := func(r float64) []XY {
		var out []XY
		for i := 0; i < 64; i++ {
			a := 2 * math.Pi * float64(i) / 64
			out = append(out, XY{r * math.Cos(a), r * math.Sin(a)})
		}
		return out
	}
	if !PolygonInside(circle(3000), circle(3000)) {
		t.Fatal("an area is not inside itself")
	}
	if PolygonInside(circle(3001), circle(3000)) {
		t.Fatal("a bigger area is inside a smaller one")
	}
	if !PolygonInside(circle(2000), circle(3000)) {
		t.Fatal("a smaller area is not inside")
	}
}
