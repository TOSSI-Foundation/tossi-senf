// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/models"
	"github.com/TOSSI-Foundation/tossi-senf/internal/sbi"
)

// validate checks a subscription against TS 29.545 6.1.6.2 and returns a
// 400 problem naming the first faulty attribute. It also fills defaults:
// sensing type OBJECT_DETECTION and, without sensRepParams, a one time
// report (TOSSI choices; TS 29.545 v0.3.0 makes both attributes optional).
func validate(s *models.SensingServiceSubscription, now time.Time) *sbi.Problem {
	missing := func(p string) *sbi.Problem {
		return sbi.NewProblem(http.StatusBadRequest, sbi.CauseMandatoryIEMissing, p+" missing", models.InvalidParam{Param: p})
	}
	wrong := func(p, why string) *sbi.Problem {
		return sbi.NewProblem(http.StatusBadRequest, sbi.CauseMandatoryIEIncorrect, why, models.InvalidParam{Param: p, Reason: why})
	}
	optWrong := func(p, why string) *sbi.Problem {
		return sbi.NewProblem(http.StatusBadRequest, sbi.CauseOptionalIEIncorrect, why, models.InvalidParam{Param: p, Reason: why})
	}
	if s.NotifURI == "" {
		return missing("/notifUri")
	}
	if u, err := url.Parse(s.NotifURI); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return wrong("/notifUri", "not an absolute http or https URI")
	}
	if s.NotifCorreID == "" {
		return missing("/notifCorreId")
	}
	// The target sensing area is mandatory in stage 2 (TS 23.137 table
	// 5.4.2-1, Sensing Service Requirements) and in the procedure of
	// TS 29.545 5.2.2.2.2; the v0.3.0 data type still marks it optional.
	if s.SensReq == nil {
		return missing("/sensReq")
	}
	if len(s.SensReq.TargetSensingArea) == 0 {
		return missing("/sensReq/targetSensingArea")
	}
	switch s.SensReq.SensingType {
	case "":
		s.SensReq.SensingType = models.ObjectDetection
	case models.ObjectDetection, models.ObjectTracking:
	default:
		return optWrong("/sensReq/sensingType", "unknown sensing type")
	}
	for i, a := range s.SensReq.TargetSensingArea {
		if a.AltInfo != nil && a.AltInfo.MinAltitude != nil && *a.AltInfo.MinAltitude > a.AltInfo.MaxAltitude {
			return optWrong(fmt.Sprintf("/sensReq/targetSensingArea/%d/altInfo", i), "minAltitude above maxAltitude")
		}
	}
	if s.SensRepParams == nil {
		s.SensRepParams = &models.SensingReportingParams{RepMode: models.OneTime}
	}
	rp := s.SensRepParams
	if rp.TimeWindow != nil {
		if !rp.TimeWindow.StopTime.After(rp.TimeWindow.StartTime) {
			return optWrong("/sensRepParams/timeWindow", "stopTime not after startTime")
		}
		if !rp.TimeWindow.StopTime.After(now) {
			return optWrong("/sensRepParams/timeWindow", "time window in the past")
		}
	}
	if rp.RepMode == "" {
		rp.RepMode = models.OneTime
	}
	switch rp.RepMode {
	case models.OneTime:
		if rp.MaxRepNum != nil {
			return optWrong("/sensRepParams/maxRepNum", "not allowed with ONE_TIME")
		}
	case models.Periodic:
		if rp.RepInterval == nil {
			return sbi.NewProblem(http.StatusBadRequest, sbi.CauseOptionalIEIncorrect, "repInterval required with PERIODIC",
				models.InvalidParam{Param: "/sensRepParams/repInterval", Reason: "required with PERIODIC"})
		}
		if *rp.RepInterval < 1 {
			return optWrong("/sensRepParams/repInterval", "must be at least 1 s")
		}
	case models.EventTrigger:
	default:
		return optWrong("/sensRepParams/repMode", "unknown reporting mode")
	}
	if rp.ExpectedRepTime != nil && rp.RepMode != models.OneTime {
		return optWrong("/sensRepParams/expectedRepTime", "only with ONE_TIME")
	}
	if rp.MaxRepNum != nil && *rp.MaxRepNum < 1 {
		return optWrong("/sensRepParams/maxRepNum", "must be at least 1")
	}
	if (rp.RepMode == models.EventTrigger) != (len(rp.EventCondList) > 0) {
		return optWrong("/sensRepParams/eventCondList", "present if and only if repMode is EVENT_TRIGGER")
	}
	for i, ev := range rp.EventCondList {
		p := fmt.Sprintf("/sensRepParams/eventCondList/%d", i)
		switch ev.EventType {
		case models.EventTimeReached:
			if ev.EventInfo == nil || ev.EventInfo.ReqTime == nil {
				return optWrong(p+"/eventInfo/reqTime", "required for TIME_REACHED")
			}
		case models.EventObjectCountExceeded:
			if ev.EventInfo == nil || ev.EventInfo.NumObjThrUp == nil {
				return optWrong(p+"/eventInfo/numObjThrUp", "required for AERIAL_OBJECT_COUNT_EXCEEDED")
			}
			if d := ev.EventInfo.NumObjThrDown; d != nil && *d > *ev.EventInfo.NumObjThrUp {
				return optWrong(p+"/eventInfo/numObjThrDown", "above numObjThrUp")
			}
		case models.EventObjectEntering, models.EventObjectLeaving, models.EventAltitudeEntering, models.EventAltitudeLeaving:
		default:
			return optWrong(p+"/eventType", "unsupported sensing event")
		}
	}
	if pp := s.SensPerfParams; pp != nil {
		for _, x := range []*float64{pp.MissDetectProb, pp.FalseAlarmProb} {
			if x != nil && (*x < 0 || *x > 1) {
				return optWrong("/sensPerfParams", "probability outside 0..1")
			}
		}
	}
	return nil
}
