// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"math"
	"math/cmplx"
	"testing"

	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
)

// sionnaTest is a run of one target with one path, delay tau(t) = tau0 +
// slope t, sampled every dt for n steps, arriving from dir.
func sionnaTest(tau0, slope, gainDB float64, dir [3]float64, dt float64, n int) *sionnaRun {
	s := &sionnaRun{CarrierHz: tFC, CouplingDB: -70, DT: dt}
	for i := range n {
		t := float64(i) * dt
		st := struct {
			T       float64 `json:"t"`
			Targets []struct {
				Name  string       `json:"name"`
				ENU   []float64    `json:"enu_m"`
				Range float64      `json:"range_m"`
				Vr    float64      `json:"vr_mps"`
				Frame int          `json:"frame"`
				Paths []sionnaPath `json:"paths"`
			} `json:"targets"`
		}{T: t}
		st.Targets = append(st.Targets, struct {
			Name  string       `json:"name"`
			ENU   []float64    `json:"enu_m"`
			Range float64      `json:"range_m"`
			Vr    float64      `json:"vr_mps"`
			Frame int          `json:"frame"`
			Paths []sionnaPath `json:"paths"`
		}{Name: "d1", ENU: []float64{0, 100, 30}, Frame: 0,
			Paths: []sionnaPath{{K: 0, Delay: tau0 + slope*t, GainDB: gainDB, DopplerHz: -slope * tFC, Arrival: dir}}})
		s.Steps = append(s.Steps, st)
	}
	s.Duration = float64(n) * dt
	return s
}

// A static path at a whole number of samples: every port receives the
// transmitted samples delayed by it, times the path gain, its phase, the
// carrier phase and the element's response to the arrival direction.
func TestSionnaEchoAndArray(t *testing.T) {
	d := 40
	tau := float64(d) / tFS
	dir := [3]float64{0.3, 0.9, 0.316}
	m, x := testMono(nil, 20000)
	m.setArray(2, 2, 0)
	m.sionna = sionnaTest(tau, 0, -60, dir, 0.01, 3)
	y := m.receive(5000, 4000)
	if len(y) != 4 {
		t.Fatalf("%d ports", len(y))
	}
	st := m.arr.Steering(m.trp, geo.Vec3{dir[0], dir[1], dir[2]})
	ph := pathPhase("d1", 0, 0)
	amp := cmplx.Rect(math.Pow(10, -60.0/20), ph) * cmplx.Exp(complex(0, -2*math.Pi*math.Mod(tFC*tau, 1)))
	var worst float64
	for u := range y {
		for k := range y[u] {
			want := complex128(x[5000+k-d]) * amp * st[u]
			worst = max(worst, cmplx.Abs(complex128(y[u][k])-want)/cmplx.Abs(want))
		}
	}
	if worst > 1e-4 {
		t.Fatalf("worst relative error %.2e", worst)
	}
	if st[1] == st[0] || st[2] == st[0] {
		t.Fatal("the arrival direction gives no phase across the array")
	}
}

// A path whose delay moves between the timeline's steps turns at its
// Doppler frequency.
func TestSionnaDoppler(t *testing.T) {
	v := 12.0 // m/s receding
	slope := 2 * v / geo.SpeedOfLight
	m, x := testMono(nil, 100000)
	m.sionna = sionnaTest(300*2/geo.SpeedOfLight, slope, -60, [3]float64{0, 1, 0}, 0.002, 10)
	from, n := int64(2000), 92160
	y := m.receive(from, n)[0]
	var prev complex128
	var turn, w float64
	const blk = 5760
	for b := 0; b+blk <= n; b += blk {
		tm := (float64(from) + float64(b) + blk/2) / tFS
		dd := int(math.Round((300*2/geo.SpeedOfLight + slope*tm) * tFS))
		var c complex128
		for k := b; k < b+blk; k++ {
			c += complex128(y[k]) * cmplx.Conj(complex128(x[int(from)+k-dd]))
		}
		if b > 0 {
			turn += cmplx.Phase(c * cmplx.Conj(prev))
			w++
		}
		prev = c
	}
	fd := turn / w / (2 * math.Pi * blk / tFS)
	want := -2 * v * tFC / geo.SpeedOfLight
	if math.Abs(fd-want) > 0.01*math.Abs(want) {
		t.Fatalf("Doppler %.1f Hz, want %.1f Hz", fd, want)
	}
}

// The truth is the targets' position relative to the receive panel.
func TestSionnaTruth(t *testing.T) {
	s := sionnaTest(1e-6, 0, -60, [3]float64{0, 1, 0}, 0.01, 3)
	s.RX = [3]float64{10, -5, 20}
	p, _ := s.truthAt(0.015)
	if len(p) != 1 || p[0] != (geo.Vec3{-10, 105, 10}) {
		t.Fatalf("truth %v", p)
	}
}
