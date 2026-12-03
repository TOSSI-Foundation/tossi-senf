// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package assign

import (
	"math"
	"testing"

	"github.com/TOSSI-Foundation/tossi-senf/internal/testvec"
)

type assignCase struct {
	Cost   [][]*float64 `json:"cost"`
	NPairs int          `json:"npairs"`
	Total  float64      `json:"total"`
}

func TestAgainstScipy(t *testing.T) {
	var cases []assignCase
	testvec.Load(t, "assign", &cases)
	if len(cases) == 0 {
		t.Fatal("no vectors")
	}
	for k, c := range cases {
		cost := make([][]float64, len(c.Cost))
		for i, row := range c.Cost {
			cost[i] = make([]float64, len(row))
			for j, x := range row {
				if x == nil {
					cost[i][j] = Forbidden
				} else {
					cost[i][j] = *x
				}
			}
		}
		a := Solve(cost)
		usedCol := map[int]bool{}
		pairs := 0
		for i, j := range a {
			if j < 0 {
				continue
			}
			if usedCol[j] {
				t.Fatalf("case %d: column %d used twice", k, j)
			}
			usedCol[j] = true
			if math.IsInf(cost[i][j], 1) {
				t.Fatalf("case %d: forbidden pair (%d,%d) assigned", k, i, j)
			}
			pairs++
		}
		if pairs != c.NPairs {
			t.Fatalf("case %d: %d pairs, scipy %d", k, pairs, c.NPairs)
		}
		if got := Cost(cost, a); math.Abs(got-c.Total) > 1e-9*math.Max(1, c.Total) {
			t.Fatalf("case %d: total %.12g, scipy %.12g", k, got, c.Total)
		}
	}
}

func TestEdges(t *testing.T) {
	if Solve(nil) != nil {
		t.Fatal("nil")
	}
	if a := Solve([][]float64{{}}); len(a) != 1 || a[0] != -1 {
		t.Fatalf("no columns: %v", a)
	}
	if a := Solve([][]float64{{Forbidden, Forbidden}}); a[0] != -1 {
		t.Fatalf("all forbidden: %v", a)
	}
	// a cheaper single pair must not beat two feasible pairs
	a := Solve([][]float64{{1, 100}, {0.5, Forbidden}})
	if a[0] != 1 || a[1] != 0 {
		t.Fatalf("cardinality first: %v", a)
	}
}
