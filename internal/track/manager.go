// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package track

import (
	"crypto/rand"
	"fmt"
	"math"
	"math/bits"

	"github.com/TOSSI-Foundation/tossi-senf/internal/assign"
	"github.com/TOSSI-Foundation/tossi-senf/internal/fusion"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/mat"
	"github.com/TOSSI-Foundation/tossi-senf/internal/stat"
)

// Status of a track (docs/senf-math.md 5.5).
type Status int

// Track states.
const (
	Tentative Status = iota
	Confirmed
)

func (s Status) String() string {
	if s == Confirmed {
		return "confirmed"
	}
	return "tentative"
}

// Config holds the tracker settings of docs/senf-math.md 5.1, 5.4 to 5.6.
type Config struct {
	Motion          Motion
	GateP           float64 // gate probability P_G
	ConfirmM        int     // M of N confirmation
	ConfirmN        int
	DeleteConfirmed int     // consecutive misses
	DeleteTentative int     // consecutive misses
	MaxPosSigma     float64 // m, sqrt(trace(P_pos)) above which a track is dropped
	InitVelSigma    float64 // m/s per axis for a new track without velocity
	MergeRounds     int     // rounds two confirmed tracks must coincide to merge
	MergeDistance   float64 // m, confirmed tracks this close are duplicates
	InitExclusion   float64 // m, no new track this close to an existing one
	StaticVr        float64 // m/s, |v_r| below which a group is static clutter (0: off)
	// TentativeVote: tentative tracks are only updated by groups that
	// passed the vote (4.4); confirmed tracks take any gated group.
	TentativeVote bool
}

// DefaultConfig is the default of docs/senf-math.md clause 5.
var DefaultConfig = Config{
	Motion: Motion{Q: 4, QVertical: 1}, GateP: 0.999, ConfirmM: 3, ConfirmN: 4,
	DeleteConfirmed: 5, DeleteTentative: 2, MaxPosSigma: 100, InitVelSigma: 25,
	MergeRounds: 3, MergeDistance: 5, InitExclusion: 20, StaticVr: 0, TentativeVote: true,
}

// Track is one tracked object.
type Track struct {
	ID      string
	Status  Status
	State   State
	Created float64 // time of creation, s
	Updated float64 // time of the last update, s
	hist    uint    // update history of the last ConfirmN rounds, bit 0 latest
	misses  int
	TRPs    []string // TRPs of the last update
}

// Manager keeps the tracks of one subscription.
type Manager struct {
	cfg    Config
	tracks []*Track
	t      float64
	start  bool
	merge  map[[2]string]int
	// NewID makes object identifiers; the default makes random UUIDs.
	NewID func() string
}

// NewManager returns an empty tracker.
func NewManager(cfg Config) *Manager {
	return &Manager{cfg: cfg, merge: map[[2]string]int{}, NewID: uuid4}
}

// Tracks returns the current tracks (shared, do not modify).
func (m *Manager) Tracks() []*Track { return m.tracks }

// Confirmed returns the confirmed tracks.
func (m *Manager) Confirmed() []*Track {
	var out []*Track
	for _, t := range m.tracks {
		if t.Status == Confirmed {
			out = append(out, t)
		}
	}
	return out
}

func uuid4() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// obsFor builds the measurements of a group for a track: position, and the
// fused velocity when it gated, else the radial velocities that the track
// can unwrap (docs/senf-math.md 5.2, 5.3).
func obsFor(st State, trps []fusion.TRP, g fusion.Group, withVel bool) Obs {
	parts := []Obs{PositionObs(g.Pos, g.Cov)}
	if withVel && g.Vel != nil {
		parts = append(parts, VelocityObs(*g.Vel, g.VelCov))
		return Stack(parts...)
	}
	for _, d := range g.Members {
		t := trps[d.TRP]
		o := RadialObs(t.Pos, d.Vr, d.SigVr, t.Period)
		if Unambiguous(st, o, t.Period) {
			parts = append(parts, o)
		}
	}
	return Stack(parts...)
}

// Unambiguous reports whether a radial velocity measured with the given
// ambiguity period can be used by a track: the predicted radial velocity
// must be known to 3 sigma within half the period, so the wrapped
// innovation is the true one (docs/senf-math.md 5.3). Unambiguous
// measurements (period 0) always qualify.
func Unambiguous(st State, o Obs, period float64) bool {
	if period <= 0 {
		return true
	}
	_, j := o.H(st.X)
	v := mat.Mul3(j, st.P, j.T()).D[0]
	return 3*math.Sqrt(v) < period/2
}

// gateObs is what gating and the assignment cost use: position, plus the
// fused velocity when there is one (docs/senf-math.md 5.4).
func gateObs(g fusion.Group, withVel bool) Obs {
	if withVel && g.Vel != nil {
		return Stack(PositionObs(g.Pos, g.Cov), VelocityObs(*g.Vel, g.VelCov))
	}
	return PositionObs(g.Pos, g.Cov)
}

func static(g fusion.Group, limit float64) bool {
	for _, d := range g.Members {
		if math.Abs(d.Vr) >= limit {
			return false
		}
	}
	return true
}

// Step processes one round at time t (seconds, non decreasing): predict,
// associate, update, start, confirm, delete and merge tracks.
func (m *Manager) Step(t float64, trps []fusion.TRP, groups []fusion.Group) {
	cfg := m.cfg
	if m.start && t < m.t {
		t = m.t // out of order rounds are processed at the current time
	}
	if m.start {
		for _, tr := range m.tracks {
			tr.State = cfg.Motion.Predict(tr.State, t-m.t)
		}
	}
	m.t, m.start = t, true

	// cost matrix with gating; useVel records whether the fused velocity
	// gated for the pair
	nt, ng := len(m.tracks), len(groups)
	cost := make([][]float64, nt)
	useVel := make([][]bool, nt)
	for i, tr := range m.tracks {
		cost[i] = make([]float64, ng)
		useVel[i] = make([]bool, ng)
		for j, g := range groups {
			cost[i][j] = assign.Forbidden
			// the vote only decides who may start a track; any gated group
			// updates a track, except static clutter for a tentative one
			if tr.Status == Tentative && (static(g, cfg.StaticVr) || (cfg.TentativeVote && !g.Candidate)) {
				continue
			}
			for _, withVel := range []bool{true, false} {
				if withVel && g.Vel == nil {
					continue
				}
				o := gateObs(g, withVel)
				d2, ld, err := o.Distance2(tr.State)
				if err == nil && d2 <= stat.Chi2Quantile(cfg.GateP, len(o.Z)) {
					cost[i][j] = d2 + ld
					useVel[i][j] = withVel
					break
				}
			}
		}
	}
	a := assign.Solve(cost)
	taken := make([]bool, ng)
	for i, tr := range m.tracks {
		updated := false
		if j := a[i]; j >= 0 {
			taken[j] = true
			if s, err := Update(tr.State, obsFor(tr.State, trps, groups[j], useVel[i][j])); err == nil {
				tr.State, tr.Updated, updated = s, t, true
				tr.TRPs = memberTRPs(trps, groups[j])
			}
		}
		tr.hist = (tr.hist<<1 | b2u(updated)) & (1<<uint(cfg.ConfirmN) - 1)
		if updated {
			tr.misses = 0
		} else {
			tr.misses++
		}
		if tr.Status == Tentative && bits.OnesCount(tr.hist) >= cfg.ConfirmM {
			tr.Status = Confirmed
		}
	}
	for j, g := range groups {
		if taken[j] || !g.Candidate || static(g, cfg.StaticVr) || m.nearTrack(g.Pos) {
			continue
		}
		if tr, ok := m.newTrack(t, trps, g); ok {
			m.tracks = append(m.tracks, tr)
		}
	}
	m.prune()
	m.mergeDuplicates()
}

// nearTrack reports whether p is within InitExclusion of a track: such a
// group is a second return of a tracked object (multipath, a split
// association), not a new object (docs/senf-math.md 5.5).
func (m *Manager) nearTrack(p geo.Vec3) bool {
	for _, tr := range m.tracks {
		if tr.State.Position().Sub(p).Norm() < m.cfg.InitExclusion {
			return true
		}
	}
	return false
}

func memberTRPs(trps []fusion.TRP, g fusion.Group) []string {
	ids := make([]string, len(g.Members))
	for i, d := range g.Members {
		ids[i] = trps[d.TRP].ID
	}
	return ids
}

func b2u(b bool) uint {
	if b {
		return 1
	}
	return 0
}

// newTrack starts a tentative track from a group: position and covariance
// from the group; the group velocity only when it passed the aliasing test
// (four or more TRPs, docs/senf-math.md 4.6) or no TRP is ambiguous, else
// zero with InitVelSigma, learnt from the next positions (two point
// initialization). Radial velocities are not used at the start: with an
// unknown velocity they cannot be unwrapped (5.5).
func (m *Manager) newTrack(t float64, trps []fusion.TRP, g fusion.Group) (*Track, bool) {
	x := mat.New(StateDim, 1)
	p := mat.New(StateDim, StateDim)
	copy(x.D[0:3], g.Pos[:])
	p.SetBlock(0, 0, g.Cov)
	ambiguous := false
	for _, d := range g.Members {
		if trps[d.TRP].Period > 0 {
			ambiguous = true
		}
	}
	if g.Vel != nil && (len(g.Members) >= 4 || !ambiguous) {
		copy(x.D[3:6], g.Vel[:])
		p.SetBlock(3, 3, g.VelCov)
	} else {
		s := m.cfg.InitVelSigma * m.cfg.InitVelSigma
		p.SetBlock(3, 3, mat.Diag(s, s, s))
	}
	st := State{X: x, P: p}
	return &Track{ID: m.NewID(), State: st, Created: t, Updated: t, hist: 1, TRPs: memberTRPs(trps, g)}, true
}

func (m *Manager) prune() {
	keep := m.tracks[:0]
	for _, tr := range m.tracks {
		limit := m.cfg.DeleteTentative
		if tr.Status == Confirmed {
			limit = m.cfg.DeleteConfirmed
		}
		ppos := tr.State.P.Block(0, 0, 3, 3)
		if tr.misses >= limit || math.Sqrt(mat.Trace(ppos)) > m.cfg.MaxPosSigma {
			continue
		}
		keep = append(keep, tr)
	}
	m.tracks = keep
}

// mergeDuplicates removes the younger of two confirmed tracks whose
// positions agree within the gate for MergeRounds rounds in a row (5.5).
func (m *Manager) mergeDuplicates() {
	seen := map[[2]string]bool{}
	gate := stat.Chi2Quantile(m.cfg.GateP, 3)
	drop := map[string]bool{}
	conf := m.Confirmed()
	for i := 0; i < len(conf); i++ {
		for j := i + 1; j < len(conf); j++ {
			a, b := conf[i], conf[j]
			if drop[a.ID] || drop[b.ID] {
				continue
			}
			key := [2]string{a.ID, b.ID}
			diff := a.State.Position().Sub(b.State.Position())
			d := mat.Col(diff[:]...)
			s := mat.Add(a.State.P.Block(0, 0, 3, 3), b.State.P.Block(0, 0, 3, 3))
			ch, err := mat.Cholesky(s)
			near := diff.Norm() < m.cfg.MergeDistance
			if !near && (err != nil || ch.Mahalanobis(d) > gate) {
				continue
			}
			seen[key] = true
			m.merge[key]++
			if m.merge[key] >= m.cfg.MergeRounds {
				young := b
				if b.Created < a.Created {
					young = a
				}
				drop[young.ID] = true
			}
		}
	}
	for k := range m.merge {
		if !seen[k] {
			delete(m.merge, k)
		}
	}
	if len(drop) == 0 {
		return
	}
	keep := m.tracks[:0]
	for _, tr := range m.tracks {
		if !drop[tr.ID] {
			keep = append(keep, tr)
		}
	}
	m.tracks = keep
}

// Velocity returns the velocity of a track in ENU.
func (t *Track) Velocity() geo.Vec3 { return t.State.Velocity() }
