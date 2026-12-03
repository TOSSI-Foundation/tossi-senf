// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package service

// The echo points of the last measurement rounds, as the sensing gNBs reported them over Ns (range, radial velocity,
// angles, power): the NMS draws them as a Range-Doppler view, as the ISAC page does from its receiver (operator
// 2026-11-28: "aren't we going to see any graph like in ISAC?"). Read only; bounded in rounds and points.

import (
	"math"
	"time"
)

const (
	keptRounds   = 20  // the last rounds kept
	keptPerRound = 400 // points kept of one round (the strongest)
)

// EchoPoint is one echo of a round, in the TRP's own terms.
type EchoPoint struct {
	TRP     int     `json:"trp"`
	RangeM  float64 `json:"range_m"`
	VrMps   float64 `json:"vr_mps"`
	AzDeg   float64 `json:"az_deg"`
	ZenDeg  float64 `json:"zen_deg"`
	PowerDB float64 `json:"power_db"`
}

// EchoRound is one measurement round's points.
type EchoRound struct {
	At     time.Time   `json:"at"`
	Points []EchoPoint `json:"points"`
}

func (s *Service) keepRound(r Round) {
	pts := make([]EchoPoint, 0, min(len(r.Points), keptPerRound))
	for _, p := range r.Points {
		db := -200.0
		if p.Power > 0 {
			db = 10 * math.Log10(p.Power)
		}
		pts = append(pts, EchoPoint{TRP: p.TRP, RangeM: p.Range, VrMps: p.Vr, AzDeg: p.Az * 180 / math.Pi,
			ZenDeg: p.Zen * 180 / math.Pi, PowerDB: db})
	}
	if len(pts) > keptPerRound { // the strongest echoes
		for i := 1; i < len(pts); i++ {
			for j := i; j > 0 && pts[j].PowerDB > pts[j-1].PowerDB; j-- {
				pts[j], pts[j-1] = pts[j-1], pts[j]
			}
		}
		pts = pts[:keptPerRound]
	}
	s.rmu.Lock()
	defer s.rmu.Unlock()
	s.rounds = append(s.rounds, EchoRound{At: r.Time, Points: pts})
	if len(s.rounds) > keptRounds {
		s.rounds = s.rounds[len(s.rounds)-keptRounds:]
	}
}

// Rounds returns the last measurement rounds' echo points (oldest first).
func (s *Service) Rounds() []EchoRound {
	s.rmu.Lock()
	defer s.rmu.Unlock()
	return append([]EchoRound(nil), s.rounds...)
}
