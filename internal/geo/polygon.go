// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package geo

// Plane geometry in a local East-North plane, for target areas and events
// (docs/senf-math.md 6.2). Polygons are lists of vertices without the
// closing repeat; edges are straight in the plane.

// XY is a point in the East-North plane, metres.
type XY [2]float64

// Winding returns the winding number of polygon pol around p (non zero
// means inside), with the crossing rule of Sunday's algorithm: upward
// edges include their start and exclude their end, downward edges the
// reverse, so a point on a shared vertex is counted once.
func Winding(pol []XY, p XY) int {
	w := 0
	n := len(pol)
	for i := 0; i < n; i++ {
		a, b := pol[i], pol[(i+1)%n]
		if a[1] <= p[1] {
			if b[1] > p[1] && cross(a, b, p) > 0 {
				w++
			}
		} else if b[1] <= p[1] && cross(a, b, p) < 0 {
			w--
		}
	}
	return w
}

// Inside reports whether p is inside the polygon.
func Inside(pol []XY, p XY) bool { return Winding(pol, p) != 0 }

// cross is the z component of (b-a) x (p-a): > 0 when p is left of a->b.
func cross(a, b, p XY) float64 {
	return (b[0]-a[0])*(p[1]-a[1]) - (p[0]-a[0])*(b[1]-a[1])
}

// SegmentsIntersect reports whether the closed segments ab and cd share a
// point.
func SegmentsIntersect(a, b, c, d XY) bool {
	d1, d2 := cross(c, d, a), cross(c, d, b)
	d3, d4 := cross(a, b, c), cross(a, b, d)
	if ((d1 > 0 && d2 < 0) || (d1 < 0 && d2 > 0)) && ((d3 > 0 && d4 < 0) || (d3 < 0 && d4 > 0)) {
		return true
	}
	return (d1 == 0 && onSegment(c, d, a)) || (d2 == 0 && onSegment(c, d, b)) ||
		(d3 == 0 && onSegment(a, b, c)) || (d4 == 0 && onSegment(a, b, d))
}

func onSegment(a, b, p XY) bool {
	return min(a[0], b[0]) <= p[0] && p[0] <= max(a[0], b[0]) &&
		min(a[1], b[1]) <= p[1] && p[1] <= max(a[1], b[1])
}

// PolygonsIntersect reports whether two simple polygons overlap or touch:
// an edge of one crosses an edge of the other, or one contains a vertex of
// the other.
func PolygonsIntersect(p, q []XY) bool {
	for i := range p {
		for j := range q {
			if SegmentsIntersect(p[i], p[(i+1)%len(p)], q[j], q[(j+1)%len(q)]) {
				return true
			}
		}
	}
	return Inside(p, q[0]) || Inside(q, p[0])
}

// PolygonInside reports whether polygon in lies within polygon out: every
// vertex of in is inside out and no edges cross properly.
func PolygonInside(in, out []XY) bool {
	for _, v := range in {
		// a vertex ON out's edge is inside it (live 2026-11-28: an AF asking exactly its authorized circle was refused,
		// TARGET_AREA_NOT_SERVABLE: every vertex sat on the edge, where the winding number can be 0)
		if !Inside(out, v) && !OnEdge(out, v) {
			return false
		}
	}
	for i := range in {
		for j := range out {
			a, b := in[i], in[(i+1)%len(in)]
			c, d := out[j], out[(j+1)%len(out)]
			d1, d2 := cross(c, d, a), cross(c, d, b)
			d3, d4 := cross(a, b, c), cross(a, b, d)
			if ((d1 > 0 && d2 < 0) || (d1 < 0 && d2 > 0)) && ((d3 > 0 && d4 < 0) || (d3 < 0 && d4 > 0)) {
				return false
			}
		}
	}
	return true
}

// edgeTolerance: how far from an edge a point still counts as on it (metres in the ENU frames used here; far below
// any area's size and far above float rounding)
const edgeTolerance = 1e-6

// OnEdge reports whether p lies on an edge of pol (within edgeTolerance).
func OnEdge(pol []XY, p XY) bool {
	for i := range pol {
		a, b := pol[i], pol[(i+1)%len(pol)]
		dx, dy := b[0]-a[0], b[1]-a[1]
		l2 := dx*dx + dy*dy
		t := 0.0
		if l2 > 0 {
			t = max(0, min(1, ((p[0]-a[0])*dx+(p[1]-a[1])*dy)/l2))
		}
		ex, ey := a[0]+t*dx-p[0], a[1]+t*dy-p[1]
		if ex*ex+ey*ey <= edgeTolerance*edgeTolerance {
			return true
		}
	}
	return false
}
