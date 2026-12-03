// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package cluster

import (
	"testing"

	"github.com/TOSSI-Foundation/tossi-senf/internal/testvec"
)

func TestAgainstScikitLearn(t *testing.T) {
	var cases []struct {
		Points [][]float64 `json:"points"`
		Eps    float64     `json:"eps"`
		MinPts int         `json:"minPts"`
		Labels []int       `json:"labels"`
	}
	testvec.Load(t, "cluster", &cases)
	if len(cases) == 0 {
		t.Fatal("no vectors")
	}
	for k, c := range cases {
		got := DBSCAN(c.Points, c.Eps, c.MinPts)
		for i := range got {
			if got[i] != c.Labels[i] {
				t.Fatalf("case %d (eps %g, minPts %d): point %d label %d, scikit-learn %d",
					k, c.Eps, c.MinPts, i, got[i], c.Labels[i])
			}
		}
	}
}

func TestSmall(t *testing.T) {
	if len(DBSCAN(nil, 1, 1)) != 0 {
		t.Fatal("empty")
	}
	l := DBSCAN([][]float64{{0}, {0.5}, {5}}, 1, 2)
	if l[0] != 0 || l[1] != 0 || l[2] != Noise {
		t.Fatalf("labels %v", l)
	}
}
