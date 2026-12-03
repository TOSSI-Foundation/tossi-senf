// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package mat holds the small dense matrices the SenF needs (3x3, 6x6 and
// measurement sized ones): products, transpose, Cholesky factorization and
// solves for symmetric positive definite matrices. Values are float64,
// row major. See docs/senf-math.md clause 9.
package mat

import (
	"errors"
	"fmt"
	"math"
)

// ErrNotPD is returned when a matrix is not symmetric positive definite.
var ErrNotPD = errors.New("mat: matrix is not positive definite")

// M is a dense row major matrix.
type M struct {
	R, C int
	D    []float64
}

// New returns a zero r x c matrix.
func New(r, c int) M {
	return M{R: r, C: c, D: make([]float64, r*c)}
}

// FromRows builds a matrix from rows of equal length.
func FromRows(rows ...[]float64) M {
	if len(rows) == 0 {
		return M{}
	}
	m := New(len(rows), len(rows[0]))
	for i, row := range rows {
		if len(row) != m.C {
			panic("mat: rows of different length")
		}
		copy(m.D[i*m.C:], row)
	}
	return m
}

// Col builds a column vector.
func Col(v ...float64) M {
	m := New(len(v), 1)
	copy(m.D, v)
	return m
}

// Identity returns the n x n identity.
func Identity(n int) M {
	m := New(n, n)
	for i := 0; i < n; i++ {
		m.D[i*n+i] = 1
	}
	return m
}

// Diag returns a square matrix with v on the diagonal.
func Diag(v ...float64) M {
	m := New(len(v), len(v))
	for i, x := range v {
		m.D[i*m.C+i] = x
	}
	return m
}

// At returns element (i, j).
func (m M) At(i, j int) float64 { return m.D[i*m.C+j] }

// Set sets element (i, j).
func (m M) Set(i, j int, v float64) { m.D[i*m.C+j] = v }

// Clone returns a deep copy.
func (m M) Clone() M {
	c := New(m.R, m.C)
	copy(c.D, m.D)
	return c
}

// T returns the transpose.
func (m M) T() M {
	t := New(m.C, m.R)
	for i := 0; i < m.R; i++ {
		for j := 0; j < m.C; j++ {
			t.D[j*t.C+i] = m.D[i*m.C+j]
		}
	}
	return t
}

// Mul returns a*b.
func Mul(a, b M) M {
	if a.C != b.R {
		panic(fmt.Sprintf("mat: Mul %dx%d by %dx%d", a.R, a.C, b.R, b.C))
	}
	p := New(a.R, b.C)
	for i := 0; i < a.R; i++ {
		for k := 0; k < a.C; k++ {
			x := a.D[i*a.C+k]
			if x == 0 {
				continue
			}
			for j := 0; j < b.C; j++ {
				p.D[i*p.C+j] += x * b.D[k*b.C+j]
			}
		}
	}
	return p
}

// Mul3 returns a*b*c.
func Mul3(a, b, c M) M { return Mul(Mul(a, b), c) }

// Add returns a+b.
func Add(a, b M) M {
	sameShape(a, b)
	s := New(a.R, a.C)
	for i := range a.D {
		s.D[i] = a.D[i] + b.D[i]
	}
	return s
}

// Sub returns a-b.
func Sub(a, b M) M {
	sameShape(a, b)
	s := New(a.R, a.C)
	for i := range a.D {
		s.D[i] = a.D[i] - b.D[i]
	}
	return s
}

// Scale returns k*a.
func Scale(k float64, a M) M {
	s := New(a.R, a.C)
	for i := range a.D {
		s.D[i] = k * a.D[i]
	}
	return s
}

// Sym returns (a + a')/2.
func Sym(a M) M {
	square(a)
	s := New(a.R, a.C)
	for i := 0; i < a.R; i++ {
		for j := 0; j < a.C; j++ {
			s.D[i*a.C+j] = 0.5 * (a.D[i*a.C+j] + a.D[j*a.C+i])
		}
	}
	return s
}

// Trace returns the sum of the diagonal.
func Trace(a M) float64 {
	square(a)
	t := 0.0
	for i := 0; i < a.R; i++ {
		t += a.D[i*a.C+i]
	}
	return t
}

// Block returns the r x c sub-matrix starting at (i, j).
func (m M) Block(i, j, r, c int) M {
	b := New(r, c)
	for k := 0; k < r; k++ {
		copy(b.D[k*c:(k+1)*c], m.D[(i+k)*m.C+j:(i+k)*m.C+j+c])
	}
	return b
}

// SetBlock copies b into m at (i, j).
func (m M) SetBlock(i, j int, b M) {
	for k := 0; k < b.R; k++ {
		copy(m.D[(i+k)*m.C+j:(i+k)*m.C+j+b.C], b.D[k*b.C:(k+1)*b.C])
	}
}

// Chol is the lower triangular Cholesky factor L of a symmetric positive
// definite matrix A = L L'.
type Chol struct{ L M }

// Cholesky factors a, which must be symmetric positive definite. Only the
// lower triangle of a is read. A pivot that is not strictly positive, or
// not finite, gives ErrNotPD.
func Cholesky(a M) (Chol, error) {
	square(a)
	n := a.R
	l := New(n, n)
	for j := 0; j < n; j++ {
		s := a.D[j*n+j]
		for k := 0; k < j; k++ {
			s -= l.D[j*n+k] * l.D[j*n+k]
		}
		if !(s > 0) || math.IsInf(s, 0) {
			return Chol{}, ErrNotPD
		}
		d := math.Sqrt(s)
		l.D[j*n+j] = d
		for i := j + 1; i < n; i++ {
			t := a.D[i*n+j]
			for k := 0; k < j; k++ {
				t -= l.D[i*n+k] * l.D[j*n+k]
			}
			l.D[i*n+j] = t / d
		}
	}
	return Chol{L: l}, nil
}

// Solve returns x with A x = b.
func (c Chol) Solve(b M) M {
	n := c.L.R
	if b.R != n {
		panic("mat: Solve dimension")
	}
	x := b.Clone()
	for col := 0; col < b.C; col++ {
		// forward: L y = b
		for i := 0; i < n; i++ {
			s := x.D[i*x.C+col]
			for k := 0; k < i; k++ {
				s -= c.L.D[i*n+k] * x.D[k*x.C+col]
			}
			x.D[i*x.C+col] = s / c.L.D[i*n+i]
		}
		// backward: L' x = y
		for i := n - 1; i >= 0; i-- {
			s := x.D[i*x.C+col]
			for k := i + 1; k < n; k++ {
				s -= c.L.D[k*n+i] * x.D[k*x.C+col]
			}
			x.D[i*x.C+col] = s / c.L.D[i*n+i]
		}
	}
	return x
}

// Inverse returns A⁻¹, symmetrized.
func (c Chol) Inverse() M { return Sym(c.Solve(Identity(c.L.R))) }

// LogDet returns ln det A.
func (c Chol) LogDet() float64 {
	s := 0.0
	for i := 0; i < c.L.R; i++ {
		s += math.Log(c.L.D[i*c.L.R+i])
	}
	return 2 * s
}

// Mahalanobis returns v' A⁻¹ v for a column vector v.
func (c Chol) Mahalanobis(v M) float64 {
	// with L y = v, v' A⁻¹ v = y' y
	n := c.L.R
	y := make([]float64, n)
	for i := 0; i < n; i++ {
		s := v.D[i]
		for k := 0; k < i; k++ {
			s -= c.L.D[i*n+k] * y[k]
		}
		y[i] = s / c.L.D[i*n+i]
	}
	d := 0.0
	for _, t := range y {
		d += t * t
	}
	return d
}

// SymEig2 returns the eigenvalues (l1 >= l2) of a symmetric 2x2 matrix and
// the angle of the eigenvector of l1, measured from the first axis towards
// the second, in (-pi/2, pi/2].
func SymEig2(a M) (l1, l2, angle float64) {
	if a.R != 2 || a.C != 2 {
		panic("mat: SymEig2 needs 2x2")
	}
	p, q, r := a.D[0], 0.5*(a.D[1]+a.D[2]), a.D[3]
	mean := 0.5 * (p + r)
	h := math.Hypot(0.5*(p-r), q)
	l1, l2 = mean+h, mean-h
	angle = 0.5 * math.Atan2(2*q, p-r)
	return l1, l2, angle
}

func sameShape(a, b M) {
	if a.R != b.R || a.C != b.C {
		panic(fmt.Sprintf("mat: shapes %dx%d and %dx%d", a.R, a.C, b.R, b.C))
	}
}

func square(a M) {
	if a.R != a.C {
		panic(fmt.Sprintf("mat: %dx%d is not square", a.R, a.C))
	}
}
