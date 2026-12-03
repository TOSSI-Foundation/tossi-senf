// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package fusion turns one round of Level C points from several TRPs into
// fused groups: point positions and covariances, clustering per TRP,
// association across TRPs, voting, fused position and velocity
// (docs/senf-math.md clause 4). It works in one ENU frame and has no
// state between rounds.
package fusion

import (
	"math"
	"sort"

	"github.com/TOSSI-Foundation/tossi-senf/internal/cluster"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/mat"
	"github.com/TOSSI-Foundation/tossi-senf/internal/stat"
)

// TRP is a sensing TRP as seen from the working frame.
type TRP struct {
	ID  string   // unique in the round, e.g. "<gNB>/<TRP id>"
	Pos geo.Vec3 // position in the working frame
	// m turns the TRP's own ENU axes into the working frame's axes.
	m [3][3]float64
	// Period is the unambiguous radial velocity interval in m/s (0: none).
	Period float64
	// PosVar are the variances of the TRP position in its own ENU axes, m^2
	// (the quantization of its coded position, docs/senf-math.md 4.1).
	PosVar geo.Vec3
}

// NewTRP places a TRP at a geodetic position in the working frame
// (docs/senf-math.md 3.1).
func NewTRP(id string, work geo.Frame, at geo.Geodetic, period float64) TRP {
	local := geo.NewFrame(at)
	t := TRP{ID: id, Pos: work.GeodeticToENU(at), Period: period}
	for j := 0; j < 3; j++ {
		var e geo.Vec3
		e[j] = 1
		c := work.Rotate(local.Unrotate(e))
		for i := 0; i < 3; i++ {
			t.m[i][j] = c[i]
		}
	}
	return t
}

func (t TRP) toWork(d geo.Vec3) geo.Vec3 {
	var w geo.Vec3
	for i := 0; i < 3; i++ {
		w[i] = t.m[i][0]*d[0] + t.m[i][1]*d[1] + t.m[i][2]*d[2]
	}
	return w
}

// Point is one Level C point (TR 38.765 option C4) in GCS angles of the
// TRP's local ENU (azimuth counter clockwise from North, zenith from up,
// radians), with standard deviations.
type Point struct {
	TRP                        int // index into the round's TRP list
	Range, Az, Zen, Vr         float64
	SigR, SigAz, SigZen, SigVr float64
	Power                      float64 // linear, > 0
}

// Located is a point turned into the working frame.
type Located struct {
	Point
	Pos geo.Vec3
	Cov mat.M // 3x3
}

// Locate computes the position and its first order covariance
// (docs/senf-math.md 4.1).
func Locate(t TRP, p Point) Located {
	u := geo.Direction(p.Az, p.Zen)
	da, dz := geo.DirectionDerivatives(p.Az, p.Zen)
	u, da, dz = t.toWork(u), t.toWork(da), t.toWork(dz)
	j := mat.New(3, 3)
	for i := 0; i < 3; i++ {
		j.Set(i, 0, u[i])
		j.Set(i, 1, p.Range*da[i])
		j.Set(i, 2, p.Range*dz[i])
	}
	c := mat.Mul3(j, mat.Diag(p.SigR*p.SigR, p.SigAz*p.SigAz, p.SigZen*p.SigZen), j.T())
	if t.PosVar != (geo.Vec3{}) {
		m := mat.New(3, 3)
		for r := 0; r < 3; r++ {
			for k := 0; k < 3; k++ {
				m.Set(r, k, t.m[r][k])
			}
		}
		c = mat.Add(c, mat.Mul3(m, mat.Diag(t.PosVar[0], t.PosVar[1], t.PosVar[2]), m.T()))
	}
	return Located{Point: p, Pos: t.Pos.Add(u.Scale(p.Range)), Cov: mat.Sym(c)}
}

// Detection is one object candidate seen by one TRP: a DBSCAN cluster of
// that TRP's points.
type Detection struct {
	TRP   int
	Pos   geo.Vec3
	Cov   mat.M
	Vr    float64
	SigVr float64
	Power float64 // sum of the cluster's point powers
	N     int     // points merged
}

// Params are the tunables of clause 4.
type Params struct {
	ScalePos, ScaleVel float64 // DBSCAN scaling, m and m/s (4.2)
	MinPts             int     // DBSCAN MinPts (4.2)
	Gate               float64 // association distance d_g, m (4.3)
	Votes              int     // voting threshold v_th (4.4)
	MaxVDOP            float64 // velocity geometry limit (4.6)
	ResidualP          float64 // chi-square level of the residual test (4.6)
	MaxSpeed           float64 // physical speed limit, m/s (4.6)
}

// DefaultParams are the defaults of docs/senf-math.md clause 4.
var DefaultParams = Params{ScalePos: 5, ScaleVel: 2, MinPts: 1, Gate: 20, Votes: 2, MaxVDOP: 10, ResidualP: 0.999, MaxSpeed: 60}

// Detect clusters each TRP's points (docs/senf-math.md 4.2). Points of one
// TRP are given in report order.
func Detect(trps []TRP, pts []Point, p Params) []Detection {
	byTRP := map[int][]Located{}
	var order []int
	for _, q := range pts {
		if _, ok := byTRP[q.TRP]; !ok {
			order = append(order, q.TRP)
		}
		byTRP[q.TRP] = append(byTRP[q.TRP], Locate(trps[q.TRP], q))
	}
	var out []Detection
	for _, ti := range order {
		ls := byTRP[ti]
		z := make([][]float64, len(ls))
		for i, l := range ls {
			z[i] = []float64{l.Pos[0] / p.ScalePos, l.Pos[1] / p.ScalePos, l.Pos[2] / p.ScalePos, l.Vr / p.ScaleVel}
		}
		labels := cluster.DBSCAN(z, 1, p.MinPts)
		groups := map[int][]Located{}
		var ids []int
		for i, lab := range labels {
			if lab == cluster.Noise {
				continue
			}
			if _, ok := groups[lab]; !ok {
				ids = append(ids, lab)
			}
			groups[lab] = append(groups[lab], ls[i])
		}
		for _, id := range ids {
			out = append(out, merge(ti, groups[id]))
		}
	}
	return out
}

// merge forms the power weighted mean of a cluster; the covariance is the
// weighted sum of the point covariances (conservative, 4.2).
func merge(trp int, ls []Located) Detection {
	tot := 0.0
	for _, l := range ls {
		tot += l.Power
	}
	d := Detection{TRP: trp, Cov: mat.New(3, 3), Power: tot, N: len(ls)}
	for _, l := range ls {
		w := l.Power / tot
		d.Pos = d.Pos.Add(l.Pos.Scale(w))
		d.Vr += w * l.Vr
		d.SigVr += w * l.SigVr
		d.Cov = mat.Add(d.Cov, mat.Scale(w, l.Cov))
	}
	return d
}

// Group is a set of detections of one object from distinct TRPs, fused.
type Group struct {
	Members   []Detection
	Pos       geo.Vec3
	Cov       mat.M
	Vel       *geo.Vec3 // nil when the geometry or the data do not allow it
	VelCov    mat.M
	Candidate bool // passed the vote, may start a track (4.4)
}

// Associate groups detections across TRPs (docs/senf-math.md 4.3).
func Associate(dets []Detection, gate float64) [][]Detection {
	idx := make([]int, len(dets))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return dets[idx[a]].Power > dets[idx[b]].Power })
	type grp struct {
		members []Detection
		sum     geo.Vec3
		trps    map[int]bool
	}
	var gs []*grp
	for _, i := range idx {
		d := dets[i]
		best, bestDist := -1, gate
		for gi, g := range gs {
			if g.trps[d.TRP] {
				continue
			}
			c := g.sum.Scale(1 / float64(len(g.members)))
			if dist := c.Sub(d.Pos).Norm(); dist <= bestDist {
				best, bestDist = gi, dist
			}
		}
		if best < 0 {
			gs = append(gs, &grp{trps: map[int]bool{}})
			best = len(gs) - 1
		}
		g := gs[best]
		g.members = append(g.members, d)
		g.sum = g.sum.Add(d.Pos)
		g.trps[d.TRP] = true
	}
	out := make([][]Detection, len(gs))
	for i, g := range gs {
		out[i] = g.members
	}
	return out
}

// Fuse computes the fused position (4.5), the velocity when possible (4.6)
// and the vote (4.4). covering returns how many of the selected TRPs cover a
// position; vref, when not nil, is a predicted velocity used to unwrap
// aliased radial velocities.
func Fuse(trps []TRP, members []Detection, p Params, covering func(geo.Vec3) int, vref *geo.Vec3) (Group, error) {
	g := Group{Members: members}
	// 4.5: information weighted mean
	info := mat.New(3, 3)
	iv := mat.New(3, 1)
	for _, d := range members {
		ch, err := mat.Cholesky(d.Cov)
		if err != nil {
			return g, err
		}
		inv := ch.Inverse()
		info = mat.Add(info, inv)
		iv = mat.Add(iv, mat.Mul(inv, mat.Col(d.Pos[:]...)))
	}
	ch, err := mat.Cholesky(info)
	if err != nil {
		return g, err
	}
	g.Cov = ch.Inverse()
	x := ch.Solve(iv)
	g.Pos = geo.Vec3{x.D[0], x.D[1], x.D[2]}
	// 4.4: vote
	need := p.Votes
	if covering != nil {
		if c := covering(g.Pos); c < need {
			need = c
		}
	}
	if need < 1 {
		need = 1
	}
	g.Candidate = len(members) >= need
	// 4.6: velocity
	g.Vel, g.VelCov = velocity(trps, members, g.Pos, p, vref)
	return g, nil
}

func velocity(trps []TRP, members []Detection, pos geo.Vec3, p Params, vref *geo.Vec3) (*geo.Vec3, mat.M) {
	n := len(members)
	if n < 3 {
		return nil, mat.M{}
	}
	h := mat.New(n, 3)
	z := make([]float64, n)
	for i, d := range members {
		t := trps[d.TRP]
		u := pos.Sub(t.Pos)
		u = u.Scale(1 / u.Norm())
		for k := 0; k < 3; k++ {
			h.Set(i, k, u[k])
		}
		z[i] = d.Vr
		if vref != nil && t.Period > 0 {
			z[i] = u.Dot(*vref) + geo.Wrap(d.Vr-u.Dot(*vref), t.Period)
		}
	}
	hth, err := mat.Cholesky(mat.Mul(h.T(), h))
	if err != nil {
		return nil, mat.M{}
	}
	if math.Sqrt(mat.Trace(hth.Inverse())) > p.MaxVDOP {
		return nil, mat.M{}
	}
	w := mat.New(n, n)
	for i, d := range members {
		w.Set(i, i, 1/(d.SigVr*d.SigVr))
	}
	a, err := mat.Cholesky(mat.Mul3(h.T(), w, h))
	if err != nil {
		return nil, mat.M{}
	}
	cv := a.Inverse()
	v := a.Solve(mat.Mul3(h.T(), w, mat.Col(z...)))
	vel := geo.Vec3{v.D[0], v.D[1], v.D[2]}
	// aliased or inconsistent radial velocities: chi-square test of the
	// weighted residual with n-3 degrees of freedom (only possible for
	// n >= 4), and the physical speed limit
	if n > 3 {
		r := mat.Sub(mat.Col(z...), mat.Mul(h, v))
		if mat.Mul3(r.T(), w, r).D[0] > stat.Chi2Quantile(p.ResidualP, n-3) {
			return nil, mat.M{}
		}
	}
	if vel.Norm() > p.MaxSpeed {
		return nil, mat.M{}
	}
	return &vel, cv
}

// Round runs clause 4 on one round: detection, association and fusion.
// Groups that fail to fuse (a singular covariance) are dropped.
func Round(trps []TRP, pts []Point, p Params, covering func(geo.Vec3) int) []Group {
	var out []Group
	for _, members := range Associate(Detect(trps, pts, p), p.Gate) {
		if g, err := Fuse(trps, members, p, covering, nil); err == nil {
			out = append(out, g)
		}
	}
	return out
}
