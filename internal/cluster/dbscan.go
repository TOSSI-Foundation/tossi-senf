// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package cluster implements DBSCAN (Ester, Kriegel, Sander, Xu, KDD 1996),
// used to merge the points one TRP reports for the same object
// (docs/senf-math.md 4.2).
package cluster

// Noise is the label of points that belong to no cluster.
const Noise = -1

// DBSCAN labels points (rows of equal dimension) with cluster numbers
// 0, 1, ... or Noise. Two points are neighbours when their Euclidean
// distance is at most eps (Definition 1); a point is a core point when its
// neighbourhood, which contains the point itself, has at least minPts
// points (Definition 2). Clusters are grown from core points in index
// order, depth first; a border point joins the first cluster that reaches
// it. This is the order scikit-learn uses, so labels can be compared.
func DBSCAN(points [][]float64, eps float64, minPts int) []int {
	n := len(points)
	labels := make([]int, n)
	for i := range labels {
		labels[i] = Noise
	}
	if n == 0 {
		return labels
	}
	eps2 := eps * eps
	nbr := make([][]int, n)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			if dist2(points[i], points[j]) <= eps2 {
				nbr[i] = append(nbr[i], j)
			}
		}
	}
	core := make([]bool, n)
	for i := range nbr {
		core[i] = len(nbr[i]) >= minPts
	}
	next := 0
	var stack []int
	for i := 0; i < n; i++ {
		if labels[i] != Noise || !core[i] {
			continue
		}
		p := i
		for {
			if labels[p] == Noise {
				labels[p] = next
				if core[p] {
					for _, q := range nbr[p] {
						if labels[q] == Noise {
							stack = append(stack, q)
						}
					}
				}
			}
			if len(stack) == 0 {
				break
			}
			p = stack[len(stack)-1]
			stack = stack[:len(stack)-1]
		}
		next++
	}
	return labels
}

func dist2(a, b []float64) float64 {
	if len(a) != len(b) {
		panic("cluster: points of different dimension")
	}
	s := 0.0
	for k := range a {
		d := a[k] - b[k]
		s += d * d
	}
	return s
}
