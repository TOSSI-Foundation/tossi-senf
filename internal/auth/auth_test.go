// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"testing"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/models"
)

func circle(lat, r float64) models.TargetSensingArea {
	return models.TargetSensingArea{TargetArea: models.GeographicArea{
		Shape: models.ShapePointUncertaintyCircle,
		Point: &models.GeographicalCoordinates{Lat: lat, Lon: 11.6}, Uncertainty: &r,
	}}
}

func TestCheck(t *testing.T) {
	t0 := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	tab := Table{Suggest: true, AFs: []AF{{
		AfID: "utm-1", SensingTypes: []models.SensingType{models.ObjectTracking, models.ObjectDetection},
		Allowed:   []models.TargetSensingArea{circle(48.1, 5000)},
		Forbidden: []models.TargetSensingArea{circle(48.13, 300)},
		Period:    &models.TimeWindow{StartTime: t0.Add(-time.Hour), StopTime: t0.Add(time.Hour)},
	}, {AfID: "det-only", SensingTypes: []models.SensingType{models.ObjectDetection}}}}
	f := geo.NewFrame(geo.Geodetic{Lat: 48.1, Lon: 11.6})
	ok := Request{AfID: "utm-1", Type: models.ObjectTracking, Areas: []models.TargetSensingArea{circle(48.1, 500)}, Frame: f, Now: t0}
	if r := tab.Check(ok); r != nil {
		t.Fatalf("rejected: %+v", r)
	}
	cases := []struct {
		name  string
		mod   func(*Request)
		cause models.FailTermCause
	}{
		{"unknown AF", func(r *Request) { r.AfID = "x" }, models.CauseNotAuthorized},
		{"no AF id", func(r *Request) { r.AfID = "" }, models.CauseNotAuthorized},
		{"type", func(r *Request) { r.AfID = "det-only" }, models.CauseTypeNotSupported},
		{"outside allowed", func(r *Request) { r.Areas = []models.TargetSensingArea{circle(48.2, 500)} }, models.CauseAreaNotServable},
		{"touches forbidden", func(r *Request) { r.Areas = []models.TargetSensingArea{circle(48.127, 200)} }, models.CauseAreaNotServable},
		{"too late", func(r *Request) { r.Now = t0.Add(2 * time.Hour) }, models.CauseTimeNotAllowed},
		{"window too long", func(r *Request) {
			r.Window = &models.TimeWindow{StartTime: t0, StopTime: t0.Add(3 * time.Hour)}
		}, models.CauseTimeNotAllowed},
	}
	for _, c := range cases {
		r := ok
		c.mod(&r)
		rej := tab.Check(r)
		if rej == nil || rej.Cause != c.cause {
			t.Fatalf("%s: %+v, want %s", c.name, rej, c.cause)
		}
	}
	// suggestions follow operator policy
	r := ok
	r.Areas = []models.TargetSensingArea{circle(48.2, 500)}
	if rej := tab.Check(r); rej.Suggestion == nil || len(rej.Suggestion.SuggTargetAreas) != 1 {
		t.Fatal("no suggested area")
	}
	tab.Suggest = false
	if rej := tab.Check(r); rej.Suggestion != nil {
		t.Fatal("suggestion against policy")
	}
	if tab.StillAllowed("utm-1", t0) != nil || tab.StillAllowed("utm-1", t0.Add(2*time.Hour)) == nil {
		t.Fatal("revocation at the end of the period")
	}
}
