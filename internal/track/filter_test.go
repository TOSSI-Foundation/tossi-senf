// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package track

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/mat"
	"github.com/TOSSI-Foundation/tossi-senf/internal/testvec"
)

type obsVec struct {
	Type   string      `json:"type"`
	Z      []float64   `json:"z"`
	R      [][]float64 `json:"R"`
	TRP    []float64   `json:"trp"`
	Period float64     `json:"period"`
}

type trackVectors struct {
	Sequences []struct {
		X0    []float64   `json:"x0"`
		P0    [][]float64 `json:"P0"`
		Steps []struct {
			Dt, Q, Qv float64
			Obs       []obsVec    `json:"obs"`
			D2        float64     `json:"d2"`
			X         []float64   `json:"x"`
			P         [][]float64 `json:"P"`
		} `json:"steps"`
	} `json:"sequences"`
	Motion []struct {
		Dt, Q, Qv float64
		F         [][]float64 `json:"Fmat"`
		QM        [][]float64 `json:"Qmat"`
	} `json:"motion"`
}

func toObs(o obsVec) Obs {
	switch o.Type {
	case "pos":
		return PositionObs(geo.Vec3{o.Z[0], o.Z[1], o.Z[2]}, mat.FromRows(o.R...))
	case "vel":
		return VelocityObs(geo.Vec3{o.Z[0], o.Z[1], o.Z[2]}, mat.FromRows(o.R...))
	default:
		return RadialObs(geo.Vec3{o.TRP[0], o.TRP[1], o.TRP[2]}, o.Z[0], math.Sqrt(o.R[0][0]), o.Period)
	}
}

func closeTo(t *testing.T, what string, got mat.M, want []float64, tol float64) {
	t.Helper()
	scale := 1.0
	for _, w := range want {
		scale = math.Max(scale, math.Abs(w))
	}
	for i := range want {
		if math.Abs(got.D[i]-want[i]) > tol*scale {
			t.Fatalf("%s[%d] = %.15g, filterpy %.15g", what, i, got.D[i], want[i])
		}
	}
}

func flat(rows [][]float64) []float64 { return mat.FromRows(rows...).D }

func TestMotionAgainstFilterpy(t *testing.T) {
	var v trackVectors
	testvec.Load(t, "track", &v)
	for _, c := range v.Motion {
		f, q := Motion{Q: c.Q, QVertical: c.Qv}.Matrices(c.Dt)
		closeTo(t, "F", f, flat(c.F), 1e-15)
		closeTo(t, "Q", q, flat(c.QM), 1e-14)
	}
}

func TestFilterAgainstFilterpy(t *testing.T) {
	var v trackVectors
	testvec.Load(t, "track", &v)
	if len(v.Sequences) == 0 {
		t.Fatal("no vectors")
	}
	steps := 0
	for si, seq := range v.Sequences {
		s := State{X: mat.Col(seq.X0...), P: mat.FromRows(seq.P0...)}
		for k, st := range seq.Steps {
			s = Motion{Q: st.Q, QVertical: st.Qv}.Predict(s, st.Dt)
			parts := make([]Obs, len(st.Obs))
			for i, o := range st.Obs {
				parts[i] = toObs(o)
			}
			o := Stack(parts...)
			d2, _, err := o.Distance2(s)
			if err != nil {
				t.Fatalf("seq %d step %d: %v", si, k, err)
			}
			if math.Abs(d2-st.D2) > 1e-7*math.Max(1, st.D2) {
				t.Fatalf("seq %d step %d: d2 %.12g, filterpy %.12g", si, k, d2, st.D2)
			}
			s, err = Update(s, o)
			if err != nil {
				t.Fatalf("seq %d step %d: %v", si, k, err)
			}
			closeTo(t, "x", s.X, st.X, 1e-9)
			closeTo(t, "P", s.P, flat(st.P), 1e-9)
			steps++
		}
	}
	t.Logf("%d filter steps agree with filterpy", steps)
}

// The analytic Jacobian of the radial velocity against central differences
// (docs/senf-math.md 5.2).
func TestRadialJacobian(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 8))
	for i := 0; i < 20000; i++ {
		trp := geo.Vec3{r.Float64()*2000 - 1000, r.Float64()*2000 - 1000, 25}
		x := mat.Col(r.Float64()*2000-1000, r.Float64()*2000-1000, 25+r.Float64()*300,
			r.Float64()*100-50, r.Float64()*100-50, r.Float64()*10-5)
		o := RadialObs(trp, 0, 1, 0)
		_, j := o.H(x)
		for k := 0; k < StateDim; k++ {
			h := 1e-5 * math.Max(1, math.Abs(x.D[k]))
			xp, xm := x.Clone(), x.Clone()
			xp.D[k] += h
			xm.D[k] -= h
			fp, _ := o.H(xp)
			fm, _ := o.H(xm)
			num := (fp[0] - fm[0]) / (2 * h)
			if math.Abs(j.D[k]-num) > 1e-6*math.Max(1, math.Abs(num)) {
				t.Fatalf("d h/d x[%d] = %g, numeric %g", k, j.D[k], num)
			}
		}
	}
}

func TestWrap(t *testing.T) {
	cases := []struct{ d, p, want float64 }{
		{0, 10, 0},
		{4.9, 10, 4.9},
		{5, 10, -5},
		{-5, 10, -5},
		{-5.1, 10, 4.9},
		{26, 10, -4},
		{-26, 10, 4},
		{37.47, 37.47, 0},
	}
	for _, c := range cases {
		if got := Wrap(c.d, c.p); math.Abs(got-c.want) > 1e-12 {
			t.Fatalf("Wrap(%g, %g) = %g, want %g", c.d, c.p, got, c.want)
		}
	}
}

// Joseph form keeps P symmetric positive definite over long runs.
func TestCovarianceStaysPD(t *testing.T) {
	r := rand.New(rand.NewPCG(9, 10))
	s := State{X: mat.Col(0, 0, 100, 10, 0, 0), P: mat.Diag(1e4, 1e4, 1e4, 625, 625, 625)}
	m := Motion{Q: 4, QVertical: 1}
	for i := 0; i < 20000; i++ {
		s = m.Predict(s, 1.024)
		o := Stack(PositionObs(s.Position(), mat.Diag(1e-6, 1e6, 25)),
			RadialObs(geo.Vec3{r.Float64() * 500, 0, 25}, 10, 0.3, 37.47))
		var err error
		if s, err = Update(s, o); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		if _, err := mat.Cholesky(s.P); err != nil {
			t.Fatalf("step %d: P not PD", i)
		}
	}
}
