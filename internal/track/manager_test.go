// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package track

import (
	"fmt"
	"math"
	"math/rand/v2"
	"testing"

	"github.com/TOSSI-Foundation/tossi-senf/internal/fusion"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/mat"
)

// four TRPs around the origin, ambiguous radial velocity (period 37.47 m/s)
func trps() []fusion.TRP {
	var out []fusion.TRP
	origin := geo.NewFrame(geo.Geodetic{Lat: 48.1, Lon: 11.6})
	for k := 0; k < 4; k++ {
		a := float64(k) * math.Pi / 2
		at := origin.ENUToGeodetic(geo.Vec3{600 * math.Cos(a), 600 * math.Sin(a), 25})
		out = append(out, fusion.NewTRP(fmt.Sprint(k), origin, at, 37.47))
	}
	return out
}

// group makes the fused group a target at p moving at v would give, with
// 1 m position noise and radial velocities wrapped by the TRP period.
func group(r *rand.Rand, ts []fusion.TRP, p, v geo.Vec3) fusion.Group {
	const sigma = 1.0
	g := fusion.Group{
		Pos: p.Add(geo.Vec3{r.NormFloat64() * sigma, r.NormFloat64() * sigma, r.NormFloat64() * sigma}),
		Cov: mat.Diag(sigma*sigma, sigma*sigma, sigma*sigma), Candidate: true,
	}
	for i, t := range ts {
		u := p.Sub(t.Pos)
		u = u.Scale(1 / u.Norm())
		vr := geo.Wrap(u.Dot(v)+r.NormFloat64()*0.1, t.Period)
		g.Members = append(g.Members, fusion.Detection{TRP: i, Pos: g.Pos, Cov: g.Cov, Vr: vr, SigVr: 0.1, Power: 1})
	}
	return g
}

func ids() func() string {
	n := 0
	return func() string { n++; return fmt.Sprint("obj-", n) }
}

func TestTracksFastAliasedTarget(t *testing.T) {
	r := rand.New(rand.NewPCG(21, 22))
	ts := trps()
	m := NewManager(DefaultConfig)
	m.NewID = ids()
	p0, v := geo.Vec3{-100, 50, 150}, geo.Vec3{47, -12, 0} // 48.5 m/s, aliased on most TRPs
	for k := 0; k < 12; k++ {
		tm := float64(k) * 1.024
		m.Step(tm, ts, []fusion.Group{group(r, ts, p0.Add(v.Scale(tm)), v)})
	}
	c := m.Confirmed()
	if len(m.Tracks()) != 1 || len(c) != 1 {
		t.Fatalf("%d tracks, %d confirmed", len(m.Tracks()), len(c))
	}
	if c[0].ID != "obj-1" {
		t.Fatalf("object id changed: %s", c[0].ID)
	}
	if d := c[0].Velocity().Sub(v).Norm(); d > 1 {
		t.Fatalf("velocity %v, truth %v", c[0].Velocity(), v)
	}
	if d := c[0].State.Position().Sub(p0.Add(v.Scale(11 * 1.024))).Norm(); d > 2 {
		t.Fatalf("position off by %g m", d)
	}
}

func TestConfirmAndDelete(t *testing.T) {
	r := rand.New(rand.NewPCG(23, 24))
	ts := trps()
	m := NewManager(DefaultConfig)
	p, v := geo.Vec3{0, 0, 100}, geo.Vec3{5, 0, 0}
	for k := 0; k < 3; k++ {
		tm := float64(k)
		m.Step(tm, ts, []fusion.Group{group(r, ts, p.Add(v.Scale(tm)), v)})
		if want := k == 2; (len(m.Confirmed()) == 1) != want {
			t.Fatalf("round %d: confirmed %d", k, len(m.Confirmed()))
		}
	}
	// the object disappears: deleted after DeleteConfirmed misses
	for k := 3; k < 3+DefaultConfig.DeleteConfirmed; k++ {
		if len(m.Tracks()) != 1 {
			t.Fatalf("deleted too early at round %d", k)
		}
		m.Step(float64(k), ts, nil)
	}
	if len(m.Tracks()) != 0 {
		t.Fatal("track not deleted")
	}
}

func TestSingleTRPGroupDoesNotStartOrFeedTentative(t *testing.T) {
	r := rand.New(rand.NewPCG(25, 26))
	ts := trps()
	m := NewManager(DefaultConfig)
	g := group(r, ts, geo.Vec3{0, 0, 100}, geo.Vec3{5, 0, 0})
	g.Candidate = false
	for k := 0; k < 5; k++ {
		m.Step(float64(k), ts, []fusion.Group{g})
	}
	if len(m.Tracks()) != 0 {
		t.Fatalf("%d tracks from groups that failed the vote", len(m.Tracks()))
	}
}

func TestNoDuplicateNearTrack(t *testing.T) {
	r := rand.New(rand.NewPCG(27, 28))
	ts := trps()
	m := NewManager(DefaultConfig)
	p, v := geo.Vec3{0, 0, 100}, geo.Vec3{5, 0, 0}
	for k := 0; k < 8; k++ {
		tm := float64(k)
		truth := group(r, ts, p.Add(v.Scale(tm)), v)
		ghost := group(r, ts, p.Add(v.Scale(tm)).Add(geo.Vec3{8, 0, 0}), v) // a multipath ghost 8 m away
		m.Step(tm, ts, []fusion.Group{truth, ghost})
	}
	if len(m.Tracks()) != 1 {
		t.Fatalf("%d tracks for one object and its ghost", len(m.Tracks()))
	}
}
