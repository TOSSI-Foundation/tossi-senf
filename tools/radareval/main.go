// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Command radareval runs Monte Carlo trials of the waveform emulation
// (internal/radar, docs/senf-math.md 7.4 to 7.8): estimation errors against
// the bounds of 7.8 at several ranges, and the false alarm rate on noise
// only CPIs against 7.7.
package main

import (
	"flag"
	"fmt"
	"math"
	"math/rand/v2"
	"sort"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/radar"
)

const deg = math.Pi / 180

func main() {
	trials := flag.Int("trials", 40, "CPIs per range")
	noiseOnly := flag.Int("noise", 20, "noise only CPIs")
	seed := flag.Uint64("seed", 1, "seed")
	rcs := flag.Float64("rcs", -12.81, "target RCS, dBsm (fixed, no fluctuation)")
	pfaNoise := flag.Float64("pfa", 1e-4, "design P_FA for the noise only runs")
	pure := flag.Bool("pure", false, "report against the pure bounds (eta 1, no floors)")
	flag.Parse()
	c := radar.Baseline()
	if *pure {
		c.SigmaFactorR, c.SigmaFactorV, c.SigmaFactorA = 1, 1, 1
		c.FloorR, c.FloorV, c.FloorA = 0, 0, 0
	}
	trp := radar.TRP{Orient: geo.Orientation{Bearing: 0}}
	rng := rand.New(rand.NewPCG(*seed, 3))
	start := time.Now()

	fmt.Printf("baseline: %.0f dBm, %d x %d, %d subcarriers, %d occasions every %.2f ms, PFA %g\n",
		c.TxPowerDBm, c.NH, c.NV, c.NSC, c.Occasions, c.Trs()*1e3, c.PFA)
	fmt.Println("range   SNR(dB)  det   RMSE/bound: R      vr     az     zen    RMSE: R(m)   vr(m/s)  az(deg) zen(deg)")
	for _, r := range []float64{200, 400, 600, 800, 1000} {
		var eR, eV, eA, eZ, bR, bV, bA, bZ, snr []float64
		det := 0
		for k := 0; k < *trials; k++ {
			// random direction in the sector, elevation 5 to 40 degrees, speed 5 to 40 m/s
			az := (rng.Float64()*100 - 50) * deg
			el := (5 + rng.Float64()*35) * deg
			pos := geo.Direction(az, math.Pi/2-el).Scale(r)
			sp := 5 + rng.Float64()*35
			h := rng.Float64() * 2 * math.Pi
			vel := geo.Vec3{sp * math.Cos(h), sp * math.Sin(h), rng.Float64()*4 - 2}
			tg := radar.Target{Pos: pos, Vel: vel, RCS: math.Pow(10, *rcs/10), Phase: rng.Float64() * 2 * math.Pi}
			mid := pos.Add(vel.Scale(c.CPI() / 2))
			taz, tzen, tr := geo.Angles(mid)
			tvr := mid.Dot(vel) / mid.Norm()
			if math.Abs(geo.Wrap(tvr, c.Period())) < 2*c.Lambda()/(2*c.CPI()) {
				k--
				continue // inside the zero Doppler cells, removed by design
			}
			dets := c.Sense(trp, []radar.Target{tg}, rng)
			var best *radar.Detection
			for i := range dets {
				d := &dets[i]
				if math.Abs(d.Range-tr) < 5 && (best == nil || d.SNR > best.SNR) {
					best = d
				}
			}
			if best == nil {
				continue
			}
			det++
			eR = append(eR, best.Range-tr)
			eV = append(eV, geo.Wrap(best.Vr-tvr, c.Period()))
			eA = append(eA, geo.Wrap(best.Az-taz, 2*math.Pi)/deg)
			eZ = append(eZ, (best.Zen-tzen)/deg)
			bR = append(bR, best.SigR)
			bV = append(bV, best.SigVr)
			bA = append(bA, best.SigAz/deg)
			bZ = append(bZ, best.SigZen/deg)
			snr = append(snr, 10*math.Log10(best.SNR))
		}
		fmt.Printf("%5.0f   %6.1f  %3d/%d       %6.2f %6.2f %6.2f %6.2f       %7.3f  %7.4f  %7.3f  %7.3f\n",
			r, median(snr), det, *trials, rms(eR)/rms(bR), rms(eV)/rms(bV), rms(eA)/rms(bA), rms(eZ)/rms(bZ),
			rms(eR), rms(eV), rms(eA), rms(eZ))
		fmt.Printf("        mean error: R %+.3f m, vr %+.4f m/s, az %+.3f deg, zen %+.3f deg\n", mean(eR), mean(eV), mean(eA), mean(eZ))
	}

	// false alarms per cell on noise only CPIs, local maximum off
	cn := c
	cn.NoLocalMax = true
	cn.PFA = *pfaNoise
	_, nmax := c.RangeBins()
	er := c.GuardR + c.TrainR
	cellsPerCPI := float64((nmax - 2*er) * (c.Occasions - 2*radar.Notch - 1))
	fa := 0
	hist := make([]int, c.Occasions)
	for k := 0; k < *noiseOnly; k++ {
		ds := cn.Sense(trp, nil, rng)
		fa += len(ds)
		for _, d := range ds {
			hist[int(math.Round(d.DopplerBin))+c.Occasions/2]++
		}
	}
	fmt.Print("false alarms by Doppler bin (-8..8 around 0, then the rest):")
	rest := 0
	for i, n := range hist {
		if i >= c.Occasions/2-8 && i <= c.Occasions/2+8 {
			fmt.Printf(" %d", n)
		} else {
			rest += n
		}
	}
	fmt.Printf(" | rest %d over %d bins\n", rest, c.Occasions-17)
	tested := cellsPerCPI * float64(*noiseOnly)
	fmt.Printf("noise only: %d CPIs, %.0f cells, %d false alarms: P_FA %.2e (design %.0e)\n", *noiseOnly, tested, fa, float64(fa)/tested, cn.PFA)
	fl := 0
	for k := 0; k < *noiseOnly; k++ {
		fl += len(c.Sense(trp, nil, rng))
	}
	fmt.Printf("with the local maximum condition: %.2f false detections per CPI\n", float64(fl)/float64(*noiseOnly))
	fmt.Printf("time %v\n", time.Since(start).Round(time.Second))
}

func rms(x []float64) float64 {
	s := 0.0
	for _, v := range x {
		s += v * v
	}
	return math.Sqrt(s / float64(max(len(x), 1)))
}

func mean(x []float64) float64 {
	s := 0.0
	for _, v := range x {
		s += v
	}
	return s / float64(max(len(x), 1))
}

func median(x []float64) float64 {
	if len(x) == 0 {
		return math.NaN()
	}
	y := append([]float64(nil), x...)
	sort.Float64s(y)
	return y[len(y)/2]
}
