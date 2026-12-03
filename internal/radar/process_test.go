// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package radar

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
)

// One target at a known geometry: the detection matches range, radial
// velocity and direction.
func TestSingleTarget(t *testing.T) {
	c := Baseline()
	trp := TRP{Orient: geo.Orientation{Bearing: 30 * deg}}
	// 400 m away at azimuth 50 (GCS, CCW from North), 30 m up... in ENU
	az, el, r := 50*deg, 15*deg, 400.0
	pos := geo.Direction(az, math.Pi/2-el).Scale(r)
	vel := geo.Vec3{12, -7, 1.5}
	tg := Target{Pos: pos, Vel: vel, RCS: 0.05, Phase: 0.3}
	rng := rand.New(rand.NewPCG(1, 2))
	start := time.Now()
	dets := c.Sense(trp, []Target{tg}, rng)
	t.Logf("one CPI (%d occasions, %d elements, %d subcarriers): %v", c.Occasions, c.NH*c.NV, c.NSC, time.Since(start))
	if len(dets) == 0 {
		t.Fatal("no detection")
	}
	best := dets[0]
	for _, d := range dets {
		if d.SNR > best.SNR {
			best = d
		}
	}
	// truth at the CPI centre
	mid := pos.Add(vel.Scale(c.CPI() / 2))
	vr := mid.Dot(vel) / mid.Norm()
	taz, tzen, tr := geo.Angles(mid)
	t.Logf("%d detections; best: R %.2f (true %.2f) vr %.3f (true %.3f) az %.2f (%.2f) zen %.2f (%.2f) SNR %.1f dB, sigmas %.3f m %.4f m/s %.3f %.3f deg",
		len(dets), best.Range, tr, best.Vr, vr, best.Az/deg, taz/deg, best.Zen/deg, tzen/deg, 10*math.Log10(best.SNR),
		best.SigR, best.SigVr, best.SigAz/deg, best.SigZen/deg)
	if math.Abs(best.Range-tr) > 1.5 || math.Abs(best.Vr-vr) > 0.1 ||
		math.Abs(geo.Wrap(best.Az-taz, 2*math.Pi)) > 1*deg || math.Abs(best.Zen-tzen) > 1*deg {
		t.Fatal("estimate off")
	}
}

// sameBeam takes radians: 2 degrees apart is the same beam within 3
// degrees, 5 degrees apart is not.
func TestSameBeamRadians(t *testing.T) {
	a := Detection{Az: 30 * deg, Zen: 80 * deg}
	if !sameBeam(a, Detection{Az: 32 * deg, Zen: 80 * deg}, 3) {
		t.Fatal("2 degrees apart not the same beam")
	}
	if sameBeam(a, Detection{Az: 35 * deg, Zen: 80 * deg}, 3) {
		t.Fatal("5 degrees apart the same beam")
	}
}
