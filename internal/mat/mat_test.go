// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package mat

import (
	"errors"
	"math"
	"testing"

	"github.com/TOSSI-Foundation/tossi-senf/internal/testvec"
)

type spdCase struct {
	A      [][]float64 `json:"a"`
	B      [][]float64 `json:"b"`
	V      []float64   `json:"v"`
	X      [][]float64 `json:"x"`
	Chol   [][]float64 `json:"chol"`
	Inv    [][]float64 `json:"inv"`
	LogDet float64     `json:"logdet"`
	Solve  [][]float64 `json:"solve"`
	Maha   float64     `json:"maha"`
	MulAX  [][]float64 `json:"mul_ax"`
}

type vectors struct {
	SPD  []spdCase `json:"spd"`
	Sym2 []struct {
		A  [][]float64 `json:"a"`
		L1 float64     `json:"l1"`
		L2 float64     `json:"l2"`
		V1 []float64   `json:"v1"`
	} `json:"sym2"`
	NotPD [][][]float64 `json:"notpd"`
}

// relClose compares with a tolerance relative to the largest entry of want.
func relClose(t *testing.T, what string, got M, want [][]float64, tol float64) {
	t.Helper()
	w := FromRows(want...)
	if got.R != w.R || got.C != w.C {
		t.Fatalf("%s: shape %dx%d, want %dx%d", what, got.R, got.C, w.R, w.C)
	}
	scale := 0.0
	for _, x := range w.D {
		scale = math.Max(scale, math.Abs(x))
	}
	for i := range w.D {
		if math.Abs(got.D[i]-w.D[i]) > tol*math.Max(scale, 1e-300) {
			t.Fatalf("%s: element %d = %.17g, numpy %.17g", what, i, got.D[i], w.D[i])
		}
	}
}

func TestAgainstNumpy(t *testing.T) {
	var v vectors
	testvec.Load(t, "mat", &v)
	if len(v.SPD) == 0 {
		t.Fatal("no vectors")
	}
	for k, c := range v.SPD {
		a := FromRows(c.A...)
		ch, err := Cholesky(a)
		if err != nil {
			t.Fatalf("case %d: %v", k, err)
		}
		relClose(t, "chol", ch.L, c.Chol, 1e-12)
		relClose(t, "solve", ch.Solve(FromRows(c.B...)), c.Solve, 1e-7)
		relClose(t, "inverse", ch.Inverse(), c.Inv, 1e-7)
		relClose(t, "mul", Mul(a, FromRows(c.X...)), c.MulAX, 1e-13)
		if d := math.Abs(ch.LogDet() - c.LogDet); d > 1e-9*math.Max(1, math.Abs(c.LogDet)) {
			t.Fatalf("case %d: logdet %g, numpy %g", k, ch.LogDet(), c.LogDet)
		}
		if d := math.Abs(ch.Mahalanobis(Col(c.V...)) - c.Maha); d > 1e-7*math.Max(1, c.Maha) {
			t.Fatalf("case %d: mahalanobis %g, numpy %g", k, ch.Mahalanobis(Col(c.V...)), c.Maha)
		}
	}
	for k, c := range v.Sym2 {
		l1, l2, ang := SymEig2(FromRows(c.A...))
		if math.Abs(l1-c.L1) > 1e-12*math.Max(1, c.L1) || math.Abs(l2-c.L2) > 1e-12*math.Max(1, c.L1) {
			t.Fatalf("sym2 %d: eig %g %g, numpy %g %g", k, l1, l2, c.L1, c.L2)
		}
		// eigenvector is defined up to sign: |cos| of the angle between them is 1
		dot := math.Cos(ang)*c.V1[0] + math.Sin(ang)*c.V1[1]
		if l1-l2 > 1e-9 && math.Abs(math.Abs(dot)-1) > 1e-9 {
			t.Fatalf("sym2 %d: eigenvector angle %g does not match %v", k, ang, c.V1)
		}
	}
	for k, a := range v.NotPD {
		if _, err := Cholesky(FromRows(a...)); !errors.Is(err, ErrNotPD) {
			t.Fatalf("notpd %d: got %v", k, err)
		}
	}
}

func TestBlocksAndTranspose(t *testing.T) {
	a := FromRows([]float64{1, 2, 3}, []float64{4, 5, 6})
	at := a.T()
	if at.R != 3 || at.C != 2 || at.At(2, 1) != 6 || at.At(0, 1) != 4 {
		t.Fatalf("transpose %+v", at)
	}
	m := New(4, 4)
	m.SetBlock(1, 2, FromRows([]float64{7, 8}, []float64{9, 10}))
	if b := m.Block(1, 2, 2, 2); b.At(0, 0) != 7 || b.At(1, 1) != 10 || m.At(2, 3) != 10 {
		t.Fatalf("block %+v", b)
	}
	if Trace(Identity(5)) != 5 {
		t.Fatal("trace")
	}
}
