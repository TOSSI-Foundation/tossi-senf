// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package monosense

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/gad"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/nsap"
	"github.com/TOSSI-Foundation/tossi-senf/internal/nssource"
)

// PLMNBCD codes a PLMN given as MCC and MNC digits ("00101", "310260") as
// the 3 octets of the PLMN Identity (TS 38.413 9.3.3.5): MCC digit 2 | 1,
// MNC digit 3 (F for two digits) | MCC digit 3, MNC digit 2 | 1.
func PLMNBCD(s string) ([3]byte, error) {
	var out [3]byte
	if len(s) != 5 && len(s) != 6 {
		return out, fmt.Errorf("monosense: PLMN %q is not 5 or 6 digits", s)
	}
	d := make([]byte, len(s))
	for i := range s {
		if s[i] < '0' || s[i] > '9' {
			return out, fmt.Errorf("monosense: PLMN %q is not digits", s)
		}
		d[i] = s[i] - '0'
	}
	mnc3 := byte(0xf)
	if len(d) == 6 {
		mnc3 = d[5]
	}
	out[0] = d[1]<<4 | d[0]
	out[1] = mnc3<<4 | d[2]
	out[2] = d[4]<<4 | d[3]
	return out, nil
}

// CircleArea is the supported sensing area of a TRP: a circle of radius m
// (in 50 m steps, rounded up) around it and an altitude band.
func CircleArea(at geo.Geodetic, radius, minAlt, maxAlt float64) nsap.Area {
	return nsap.Area{
		Circle:   &nsap.Circle{Reference: gad.EncodePoint(gad.Point{Lat: at.Lat, Lon: at.Lon}), Radius: max(1, int(math.Ceil(radius/50)))},
		Altitude: &nsap.AltitudeRange{Higher: int(math.Round(maxAlt)), Lower: int(math.Round(minAlt))},
	}
}

// sfnSlot returns the SFN and the slot in the frame of radio time ts
// (samples), given the radio time of the start of SFN 0, the sample rate
// and the numerology. Slots of one numerology up to 30 kHz have equal
// lengths; above, the slot in the half subframe is approximate by up to
// the longer first cyclic prefix.
func sfnSlot(ts uint64, sfn0 int64, fs float64, mu int) (sfn, slot int) {
	frame := int64(math.Round(fs * 0.01))
	period := 1024 * frame
	d := (int64(ts) - sfn0) % period
	if d < 0 {
		d += period
	}
	slots := int64(10 << mu)
	return int(d / frame), int(d % frame * slots / frame)
}

// timeStamp is the Time Stamp of a measurement centred on radio time ts
// (TS 38.483 9.2.1.17: SFN and slot index), with the absolute time of the
// optional TOSSI field (the wall clock time at which the radio's sample 0
// would have been, plus ts).
func (s *sensor) timeStamp(ts uint64) nsap.TimeStamp {
	sfn0, known := s.tapr.SFN0()
	if !known && !s.warnedSFN {
		s.warnedSFN = true
		s.log.Warn("the gNB gives no SFN reference; SFN 0 taken at radio time 0")
	}
	sfn, slot := sfnSlot(ts, sfn0, s.g.FS, s.cfg.Mu)
	ntp := nssource.TimeToNTP(s.start.Add(secondsDuration(float64(ts) / s.g.FS)))
	return nsap.TimeStamp{SFN: sfn, SCS: s.cfg.Mu, Slot: slot, NTP: &ntp}
}

// checkSFN logs the slots of the frame in which the gNB did not transmit
// in the first CPI: with the gNB's SFN reference they are its uplink slots
// (DDDSU at 30 kHz: 4, 9, 14, 19), a check that the reported SFN and slot
// are the gNB's.
func (s *sensor) checkSFN(tx []complex64, from uint64) {
	sfn0, known := s.tapr.SFN0()
	frame := int64(math.Round(s.g.FS * 0.01))
	slotLen := frame / int64(10<<s.cfg.Mu)
	// the first slot boundary at or after from
	d := (int64(from) - sfn0) % slotLen
	if d < 0 {
		d += slotLen
	}
	first := int64(0)
	if d != 0 {
		first = slotLen - d
	}
	var energy []float64
	var slots []int
	for b := first; b+slotLen <= int64(len(tx)); b += slotLen {
		var e float64
		for _, v := range tx[b : b+slotLen] {
			e += float64(real(v)*real(v) + imag(v)*imag(v))
		}
		_, sl := sfnSlot(from+uint64(b+slotLen/2), sfn0, s.g.FS, s.cfg.Mu)
		energy = append(energy, e)
		slots = append(slots, sl)
	}
	if len(energy) == 0 {
		return
	}
	sorted := append([]float64(nil), energy...)
	sort.Float64s(sorted)
	med := sorted[len(sorted)/2]
	seen := map[int]bool{}
	var silent []int
	for i, e := range energy {
		if e < 0.01*med && !seen[slots[i]] {
			seen[slots[i]] = true
			silent = append(silent, slots[i])
		}
	}
	sort.Ints(silent)
	s.log.Info("SFN reference", "known", known, "sfn0_radio_ts", sfn0, "slots_without_downlink", silent)
}

func secondsDuration(x float64) time.Duration { return time.Duration(x * float64(time.Second)) }
