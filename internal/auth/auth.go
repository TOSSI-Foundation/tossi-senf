// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package auth authorizes sensing service requests with the AF
// authorization data of TS 23.137 table 5.1.2-1 (pre-configured, clause
// 5.1.2 c) and gives the TS 29.545 table 6.1.7.3-1 cause on rejection.
package auth

import (
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/area"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/models"
)

// AF is the authorization data of one AF.
type AF struct {
	AfID         string                     `yaml:"afId"`
	SensingTypes []models.SensingType       `yaml:"sensingTypes"`
	Allowed      []models.TargetSensingArea `yaml:"allowedAreas"`   // empty: everywhere
	Forbidden    []models.TargetSensingArea `yaml:"forbiddenAreas"` // empty: nowhere
	Period       *models.TimeWindow         `yaml:"period"`         // nil: always
}

// Table is the authorization data of all AFs.
type Table struct {
	AFs []AF
	// Suggest includes suggested values in a rejection (operator policy,
	// TS 29.545 5.2.2.2.2).
	Suggest bool
	// Undulation is the geoid height used for altitude ranges (area.New).
	Undulation float64
}

// Rejection is a failed authorization.
type Rejection struct {
	Cause      models.FailTermCause
	Detail     string
	Suggestion *models.SuggestedSensingInfo
}

// Request is what is authorized: the AF, the sensing type, the target
// areas and the time window (nil: from now on).
type Request struct {
	AfID   string
	Type   models.SensingType
	Areas  []models.TargetSensingArea
	Window *models.TimeWindow
	Frame  geo.Frame
	Now    time.Time
}

// Check returns nil when the request is authorized.
func (t Table) Check(r Request) *Rejection {
	var af *AF
	for i := range t.AFs {
		if t.AFs[i].AfID == r.AfID {
			af = &t.AFs[i]
		}
	}
	if af == nil || r.AfID == "" {
		return &Rejection{Cause: models.CauseNotAuthorized, Detail: "unknown AF " + r.AfID}
	}
	if !typeAllowed(af.SensingTypes, r.Type) {
		rej := &Rejection{Cause: models.CauseTypeNotSupported, Detail: "sensing type " + string(r.Type) + " not allowed"}
		if t.Suggest && len(af.SensingTypes) > 0 {
			rej.Suggestion = &models.SuggestedSensingInfo{SuggSensingType: af.SensingTypes[0]}
		}
		return rej
	}
	if !t.areaAllowed(af, r) {
		rej := &Rejection{Cause: models.CauseAreaNotServable, Detail: "target sensing area outside the authorized area"}
		if t.Suggest && len(af.Allowed) > 0 {
			rej.Suggestion = &models.SuggestedSensingInfo{SuggTargetAreas: af.Allowed}
		}
		return rej
	}
	if af.Period != nil {
		start, stop := r.Now, time.Time{}
		if r.Window != nil {
			start, stop = r.Window.StartTime, r.Window.StopTime
		}
		ok := !start.Before(af.Period.StartTime) && !r.Now.After(af.Period.StopTime) &&
			(stop.IsZero() || !stop.After(af.Period.StopTime))
		if !ok {
			rej := &Rejection{Cause: models.CauseTimeNotAllowed, Detail: "time window outside the authorized period"}
			if t.Suggest {
				w := *af.Period
				rej.Suggestion = &models.SuggestedSensingInfo{SuggTimeWindow: &w}
			}
			return rej
		}
	}
	return nil
}

// StillAllowed reports whether an authorized subscription may continue at
// now (revocation when the period ends, TS 23.137 5.1.2).
func (t Table) StillAllowed(afID string, now time.Time) *Rejection {
	for _, af := range t.AFs {
		if af.AfID != afID {
			continue
		}
		if af.Period != nil && now.After(af.Period.StopTime) {
			return &Rejection{Cause: models.CauseTimeNotAllowed, Detail: "authorized period ended"}
		}
		return nil
	}
	return &Rejection{Cause: models.CauseNotAuthorized, Detail: "AF no longer authorized"}
}

func typeAllowed(types []models.SensingType, t models.SensingType) bool {
	if t == "" {
		t = models.ObjectDetection
	}
	for _, x := range types {
		if x == t {
			return true
		}
	}
	return false
}

func (t Table) areaAllowed(af *AF, r Request) bool {
	build := func(ts []models.TargetSensingArea) ([]area.Area, bool) {
		var out []area.Area
		for _, x := range ts {
			a, err := area.New(r.Frame, x.TargetArea, x.AltInfo, t.Undulation)
			if err != nil {
				return nil, false
			}
			out = append(out, a)
		}
		return out, true
	}
	targets, ok := build(r.Areas)
	if !ok {
		return false
	}
	allowed, ok1 := build(af.Allowed)
	forbidden, ok2 := build(af.Forbidden)
	if !ok1 || !ok2 {
		return false // broken configuration rejects rather than allows
	}
	for _, tg := range targets {
		if len(allowed) > 0 {
			in := false
			for _, a := range allowed {
				if tg.Within(a) {
					in = true
				}
			}
			if !in {
				return false
			}
		}
		for _, f := range forbidden {
			if tg.Intersects(f) {
				return false
			}
		}
	}
	return true
}
