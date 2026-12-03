// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package assign solves the linear assignment problem used for global
// nearest neighbour association (docs/senf-math.md 5.4) and for the
// evaluation metrics (clause 8).
package assign

import "math"

// Forbidden marks a pair that must not be assigned (outside the gate).
var Forbidden = math.Inf(1)

// Solve returns, for each row, the assigned column or -1. It maximizes the
// number of assigned pairs that are not Forbidden and, among those, minimizes
// the total cost. cost is rows x cols, any shape, with finite values or
// Forbidden.
//
// Method: forbidden cells get a cost larger than the sum of all finite
// costs, so any solution with fewer forbidden pairs is cheaper; the square
// or wide problem is then solved with the Hungarian method with potentials
// (shortest augmenting paths, O(n² m)); assignments to forbidden cells are
// dropped at the end.
func Solve(cost [][]float64) []int {
	n := len(cost)
	if n == 0 {
		return nil
	}
	m := len(cost[0])
	out := make([]int, n)
	for i := range out {
		out[i] = -1
	}
	if m == 0 {
		return out
	}
	big := 1.0
	for _, row := range cost {
		if len(row) != m {
			panic("assign: ragged cost matrix")
		}
		for _, c := range row {
			if !math.IsInf(c, 1) {
				if math.IsNaN(c) || math.IsInf(c, -1) {
					panic("assign: cost must be finite or Forbidden")
				}
				big += math.Abs(c)
			}
		}
	}
	big *= 2
	// The algorithm needs rows <= cols; transpose otherwise.
	transposed := n > m
	rows, cols := n, m
	at := func(i, j int) float64 {
		if transposed {
			i, j = j, i
		}
		c := cost[i][j]
		if math.IsInf(c, 1) {
			return big
		}
		return c
	}
	if transposed {
		rows, cols = m, n
	}
	rowOf := hungarian(rows, cols, at)
	for j := 1; j <= cols; j++ {
		i := rowOf[j]
		if i == 0 {
			continue
		}
		r, c := i-1, j-1
		if transposed {
			r, c = c, r
		}
		if !math.IsInf(cost[r][c], 1) {
			out[r] = c
		}
	}
	return out
}

// hungarian solves the rows x cols problem (rows <= cols) with 1-based
// potentials u, v and returns rowOf[col] (1-based row, 0 = free).
func hungarian(rows, cols int, at func(i, j int) float64) []int {
	u := make([]float64, rows+1)
	v := make([]float64, cols+1)
	rowOf := make([]int, cols+1)
	way := make([]int, cols+1)
	minv := make([]float64, cols+1)
	used := make([]bool, cols+1)
	for i := 1; i <= rows; i++ {
		rowOf[0] = i
		j0 := 0
		for j := range minv {
			minv[j] = math.Inf(1)
			used[j] = false
		}
		for {
			used[j0] = true
			i0 := rowOf[j0]
			delta := math.Inf(1)
			j1 := 0
			for j := 1; j <= cols; j++ {
				if used[j] {
					continue
				}
				cur := at(i0-1, j-1) - u[i0] - v[j]
				if cur < minv[j] {
					minv[j] = cur
					way[j] = j0
				}
				if minv[j] < delta {
					delta = minv[j]
					j1 = j
				}
			}
			for j := 0; j <= cols; j++ {
				if used[j] {
					u[rowOf[j]] += delta
					v[j] -= delta
				} else {
					minv[j] -= delta
				}
			}
			j0 = j1
			if rowOf[j0] == 0 {
				break
			}
		}
		for j0 != 0 {
			j1 := way[j0]
			rowOf[j0] = rowOf[j1]
			j0 = j1
		}
	}
	return rowOf
}

// Cost returns the total cost of an assignment (pairs with -1 are skipped).
func Cost(cost [][]float64, a []int) float64 {
	s := 0.0
	for i, j := range a {
		if j >= 0 {
			s += cost[i][j]
		}
	}
	return s
}
