// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package expose turns tracks into TS 29.545 sensing results: position as
// a TS 29.572 PointAltitudeUncertainty, velocity as a VelocityEstimate and
// the reported performance parameters (docs/senf-math.md 2.6, 6.1).
package expose

import (
	"math"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/mat"
	"github.com/TOSSI-Foundation/tossi-senf/internal/models"
	"github.com/TOSSI-Foundation/tossi-senf/internal/stat"
	"github.com/TOSSI-Foundation/tossi-senf/internal/track"
)

const (
	kmh = 3.6
	deg = 180 / math.Pi
)

// Local is a track state in the local ENU frame at the object position.
type Local struct {
	At     geo.Geodetic
	Vel    geo.Vec3
	PosCov mat.M // 3x3, local ENU
	VelCov mat.M // 3x3, local ENU
}

// ToLocal moves a track state from the working frame to the local ENU
// frame at the object (rotation M = R_obj R_work', docs/senf-math.md 6.1).
func ToLocal(work geo.Frame, s track.State) Local {
	at := work.ENUToGeodetic(s.Position())
	obj := geo.NewFrame(at)
	m := mat.New(3, 3)
	for j := 0; j < 3; j++ {
		var e geo.Vec3
		e[j] = 1
		c := obj.Rotate(work.Unrotate(e))
		for i := 0; i < 3; i++ {
			m.Set(i, j, c[i])
		}
	}
	v := obj.Rotate(work.Unrotate(s.Velocity()))
	return Local{
		At:     at,
		Vel:    v,
		PosCov: mat.Sym(mat.Mul3(m, s.P.Block(0, 0, 3, 3), m.T())),
		VelCov: mat.Sym(mat.Mul3(m, s.P.Block(3, 3, 3, 3), m.T())),
	}
}

// Ellipse returns the horizontal ellipse of a 2x2 (East, North) covariance
// at confidence c (0..1): semi axes k sqrt(lambda), k^2 = chi2_2^-1(c), and
// the major axis orientation in degrees clockwise from North, in [0, 180).
func Ellipse(c2 mat.M, c float64) (semiMajor, semiMinor, orientation float64) {
	l1, l2, ang := mat.SymEig2(c2)
	k := math.Sqrt(stat.Chi2Quantile(c, 2))
	// ang is measured from East towards North; clockwise from North is 90 - ang
	o := math.Mod(90-ang*deg, 180)
	if o < 0 {
		o += 180
	}
	return k * math.Sqrt(math.Max(l1, 0)), k * math.Sqrt(math.Max(l2, 0)), o
}

// VerticalHalfWidth returns the half width of the interval holding the
// vertical error with probability c: Phi^-1((1+c)/2) sigma.
func VerticalHalfWidth(variance, c float64) float64 {
	return stat.NormalQuantile((1+c)/2) * math.Sqrt(math.Max(variance, 0))
}

func f64(v float64) *float64 { return &v }

func clamp(v, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, v)) }

// Location returns the PointAltitudeUncertainty of a local state with the
// horizontal and vertical confidence c (0..1).
func Location(l Local, c float64) models.GeographicArea {
	maj, minr, o := Ellipse(l.PosCov.Block(0, 0, 2, 2), c)
	ori := int(math.Round(o))
	if ori == 180 {
		ori = 0
	}
	pct := int(math.Round(100 * c))
	return models.GeographicArea{
		Shape:               models.ShapePointAltitudeUncertainty,
		Point:               &models.GeographicalCoordinates{Lat: l.At.Lat, Lon: l.At.Lon},
		Altitude:            f64(clamp(l.At.H, -32767, 32767)),
		UncertaintyEllipse:  &models.UncertaintyEllipse{SemiMajor: maj, SemiMinor: minr, OrientationMajor: ori},
		UncertaintyAltitude: f64(VerticalHalfWidth(l.PosCov.At(2, 2), c)),
		Confidence:          &pct,
		VConfidence:         &pct,
	}
}

// Velocity returns the HorizontalWithVerticalVelocityAndUncertainty of a
// local state: speeds in km/h, bearing in whole degrees clockwise from
// North, uncertainties at confidence c (horizontal: the largest axis of the
// c ellipse; vertical: the c interval).
func Velocity(l Local, c float64) models.VelocityEstimate {
	v := l.Vel
	b := int(math.Round(math.Mod(math.Atan2(v[0], v[1])*deg+360, 360)))
	if b == 360 {
		b = 0
	}
	hu, _, _ := Ellipse(l.VelCov.Block(0, 0, 2, 2), c)
	dir := models.Upward
	if v[2] < -1e-9 { // rounding of the frame rotation can turn 0 into -1e-16
		dir = models.Downward
	}
	return models.VelocityEstimate{
		HSpeed:       clamp(kmh*math.Hypot(v[0], v[1]), 0, 2047),
		Bearing:      b,
		VSpeed:       f64(clamp(kmh*math.Abs(v[2]), 0, 255)),
		VDirection:   dir,
		HUncertainty: f64(clamp(kmh*hu, 0, 255)),
		VUncertainty: f64(clamp(kmh*VerticalHalfWidth(l.VelCov.At(2, 2), c), 0, 255)),
	}
}

// Result builds the sensing result of one track.
func Result(work geo.Frame, tr *track.Track, detect time.Time, c float64) models.SensingResult {
	l := ToLocal(work, tr.State)
	loc := Location(l, c)
	vel := Velocity(l, c)
	t := detect.UTC()
	return models.SensingResult{ObjID: tr.ID, LocInfo: &loc, DetectTime: &t, Velocity: &vel}
}

// Performance returns the reported sensing performance parameters of a
// set of tracks: horizontal, vertical and velocity accuracy at 90 %
// (TS 29.571 SensingPerfParams), the worst over the tracks. For no tracks it
// returns nil.
func Performance(work geo.Frame, trs []*track.Track) *models.SensingPerfParams {
	if len(trs) == 0 {
		return nil
	}
	var h, v, vel float64
	k2 := math.Sqrt(stat.Chi2Quantile(0.9, 2))
	k3 := math.Sqrt(stat.Chi2Quantile(0.9, 3))
	for _, tr := range trs {
		l := ToLocal(work, tr.State)
		l1, _, _ := mat.SymEig2(l.PosCov.Block(0, 0, 2, 2))
		h = math.Max(h, k2*math.Sqrt(math.Max(l1, 0)))
		v = math.Max(v, VerticalHalfWidth(l.PosCov.At(2, 2), 0.9))
		// bound: the largest eigenvalue is at most the trace
		vel = math.Max(vel, k3*math.Sqrt(math.Max(mat.Trace(l.VelCov), 0)))
	}
	return &models.SensingPerfParams{
		AccPositioningEst: &models.AccuracyPositioningEstimate{HorizontalAcc: f64(h), VerticalAcc: f64(v)},
		AccVelocityEst:    &models.AccuracyVelocityEstimate{VelocityAcc: f64(vel)},
	}
}
