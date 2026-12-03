// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package track estimates object states from fused sensing measurements:
// nearly constant velocity motion model, extended Kalman filter with the
// Joseph form update, Mahalanobis gating (docs/senf-math.md clause 5).
package track

import (
	"errors"
	"math"

	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/mat"
)

// StateDim is the length of the state (E, N, U, vE, vN, vU).
const StateDim = 6

// State is a Gaussian estimate in a local ENU frame.
type State struct {
	X mat.M // 6x1
	P mat.M // 6x6
}

// Position returns the position part of the state.
func (s State) Position() geo.Vec3 { return geo.Vec3{s.X.D[0], s.X.D[1], s.X.D[2]} }

// Velocity returns the velocity part of the state.
func (s State) Velocity() geo.Vec3 { return geo.Vec3{s.X.D[3], s.X.D[4], s.X.D[5]} }

// Motion is the continuous white noise acceleration model: q and qVertical
// are the acceleration power spectral densities (m²/s³) of the horizontal
// axes and of the vertical axis (docs/senf-math.md 5.1).
type Motion struct {
	Q, QVertical float64
}

// Matrices returns F(T) and Q(T).
func (m Motion) Matrices(dt float64) (f, q mat.M) {
	f = mat.Identity(StateDim)
	q = mat.New(StateDim, StateDim)
	t2, t3 := dt*dt, dt*dt*dt
	for axis := 0; axis < 3; axis++ {
		f.Set(axis, axis+3, dt)
		s := m.Q
		if axis == 2 {
			s = m.QVertical
		}
		q.Set(axis, axis, s*t3/3)
		q.Set(axis, axis+3, s*t2/2)
		q.Set(axis+3, axis, s*t2/2)
		q.Set(axis+3, axis+3, s*dt)
	}
	return f, q
}

// Predict moves the state dt seconds ahead.
func (m Motion) Predict(s State, dt float64) State {
	if dt < 0 {
		panic("track: negative prediction interval")
	}
	f, q := m.Matrices(dt)
	return State{X: mat.Mul(f, s.X), P: mat.Sym(mat.Add(mat.Mul3(f, s.P, f.T()), q))}
}

// Obs is one measurement: z with the model h(x) and its Jacobian, noise R,
// and for each row the period by which the innovation is wrapped (0: no
// wrap). A radial velocity measured with an unambiguous interval V_a has
// period V_a (docs/senf-math.md 3.3).
type Obs struct {
	Z    []float64
	H    func(x mat.M) (hx []float64, jac mat.M)
	R    mat.M
	Wrap []float64
}

// ErrSingular is returned when the innovation covariance is not positive
// definite; the measurement is not applied.
var ErrSingular = errors.New("track: innovation covariance not positive definite")

// Innovation returns the innovation, its covariance factor and the
// Jacobian at s.
func (o Obs) Innovation(s State) (nu mat.M, sc mat.Chol, jac mat.M, err error) {
	hx, jac := o.H(s.X)
	nu = mat.New(len(o.Z), 1)
	for i := range o.Z {
		d := o.Z[i] - hx[i]
		if o.Wrap != nil && o.Wrap[i] > 0 {
			d = Wrap(d, o.Wrap[i])
		}
		nu.D[i] = d
	}
	sm := mat.Sym(mat.Add(mat.Mul3(jac, s.P, jac.T()), o.R))
	sc, err = mat.Cholesky(sm)
	if err != nil {
		return nu, sc, jac, ErrSingular
	}
	return nu, sc, jac, nil
}

// Distance2 returns the squared Mahalanobis distance of the innovation and
// ln det S, used for gating and as the assignment cost (docs/senf-math.md
// 5.4).
func (o Obs) Distance2(s State) (d2, logDetS float64, err error) {
	nu, sc, _, err := o.Innovation(s)
	if err != nil {
		return math.Inf(1), 0, err
	}
	return sc.Mahalanobis(nu), sc.LogDet(), nil
}

// Update applies o to s with the Joseph form (docs/senf-math.md 5.3).
func Update(s State, o Obs) (State, error) {
	nu, sc, jac, err := o.Innovation(s)
	if err != nil {
		return s, err
	}
	// K = P H' S⁻¹, computed as (S⁻¹ H P)' since S and P are symmetric
	k := sc.Solve(mat.Mul(jac, s.P)).T()
	x := mat.Add(s.X, mat.Mul(k, nu))
	ikh := mat.Sub(mat.Identity(StateDim), mat.Mul(k, jac))
	p := mat.Add(mat.Mul3(ikh, s.P, ikh.T()), mat.Mul3(k, o.R, k.T()))
	return State{X: x, P: mat.Sym(p)}, nil
}

// Wrap returns d moved by a multiple of period into [-period/2, period/2).
func Wrap(d, period float64) float64 { return geo.Wrap(d, period) }

// PositionObs measures the position p with covariance c (3x3).
func PositionObs(p geo.Vec3, c mat.M) Obs {
	return Obs{
		Z: p[:],
		H: func(x mat.M) ([]float64, mat.M) {
			j := mat.New(3, StateDim)
			j.Set(0, 0, 1)
			j.Set(1, 1, 1)
			j.Set(2, 2, 1)
			return []float64{x.D[0], x.D[1], x.D[2]}, j
		},
		R: c,
	}
}

// VelocityObs measures the velocity v with covariance c (3x3).
func VelocityObs(v geo.Vec3, c mat.M) Obs {
	return Obs{
		Z: v[:],
		H: func(x mat.M) ([]float64, mat.M) {
			j := mat.New(3, StateDim)
			j.Set(0, 3, 1)
			j.Set(1, 4, 1)
			j.Set(2, 5, 1)
			return []float64{x.D[3], x.D[4], x.D[5]}, j
		},
		R: c,
	}
}

// RadialObs measures the radial velocity vr seen from a TRP at trp (ENU),
// with standard deviation sigma and unambiguous interval period (0 if
// unambiguous). h(x) = û'v with û = (p - trp)/|p - trp| and the Jacobian of
// docs/senf-math.md 5.2.
func RadialObs(trp geo.Vec3, vr, sigma, period float64) Obs {
	return Obs{
		Z: []float64{vr},
		H: func(x mat.M) ([]float64, mat.M) {
			r := geo.Vec3{x.D[0] - trp[0], x.D[1] - trp[1], x.D[2] - trp[2]}
			v := geo.Vec3{x.D[3], x.D[4], x.D[5]}
			rho := r.Norm()
			j := mat.New(1, StateDim)
			if rho == 0 {
				return []float64{0}, j
			}
			u := r.Scale(1 / rho)
			h := u.Dot(v)
			for k := 0; k < 3; k++ {
				j.Set(0, k, (v[k]-u[k]*h)/rho)
				j.Set(0, k+3, u[k])
			}
			return []float64{h}, j
		},
		R:    mat.Diag(sigma * sigma),
		Wrap: []float64{period},
	}
}

// Stack joins observations into one with a block diagonal noise matrix.
func Stack(obs ...Obs) Obs {
	n := 0
	for _, o := range obs {
		n += len(o.Z)
	}
	z := make([]float64, 0, n)
	wrap := make([]float64, 0, n)
	r := mat.New(n, n)
	off := 0
	for _, o := range obs {
		z = append(z, o.Z...)
		if o.Wrap != nil {
			wrap = append(wrap, o.Wrap...)
		} else {
			wrap = append(wrap, make([]float64, len(o.Z))...)
		}
		r.SetBlock(off, off, o.R)
		off += len(o.Z)
	}
	return Obs{
		Z: z,
		H: func(x mat.M) ([]float64, mat.M) {
			hx := make([]float64, 0, n)
			j := mat.New(n, StateDim)
			row := 0
			for _, o := range obs {
				h, jj := o.H(x)
				hx = append(hx, h...)
				j.SetBlock(row, 0, jj)
				row += len(h)
			}
			return hx, j
		},
		R:    r,
		Wrap: wrap,
	}
}
