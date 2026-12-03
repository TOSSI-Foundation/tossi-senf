// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/models"
)

// The NEF SensingService API types, TS 29.522 V20.1.0 clause 5.49.5, with
// the FFS parts in the TS 29.545 forms (as the TOSSI NEF carries them).

type sensingSrvSubs struct {
	SensReq      sensingSrvReqInfo `json:"sensReq"`
	SensRepParam sensingSrvRepInfo `json:"sensRepParam"`
	NotifURI     string            `json:"notifUri"`
	NotifCorrID  string            `json:"notifCorrId,omitempty"`
}

type sensingSrvReqInfo struct {
	SensingType   string                       `json:"sensingType"`
	ExtTargetArea models.GeographicArea        `json:"extTargetArea"`
	AltitudeInfo  *models.SensingAltitudeRange `json:"altitudeInfo,omitempty"`
}

type sensingSrvRepInfo struct {
	TimeWindow    timeWindow                     `json:"timeWindow"`
	ReportMode    string                         `json:"reportMode"`
	MaxReportNbr  *int                           `json:"maxReportNbr,omitempty"`
	RepPeriod     *int                           `json:"repPeriod,omitempty"` // ms
	EventCondList []models.SensingEventCondition `json:"eventCondList,omitempty"`
}

type timeWindow struct {
	StartTime time.Time `json:"startTime"`
	StopTime  time.Time `json:"stopTime"`
}

type sensingSrvNotif struct {
	NotifCorrID      string                 `json:"notifCorrId"`
	ReportIdentifier string                 `json:"reportIdentifier"`
	SensingResults   []models.SensingResult `json:"sensingResults"`
	Cause            models.FailTermCause   `json:"cause"`
	TerminationInd   bool                   `json:"terminationInd"`
}

// toNEF turns the Nsenf subscription into the NEF one. timeWindow is
// mandatory there: now for one hour.
func toNEF(s models.SensingServiceSubscription, interval int) sensingSrvSubs {
	t := s.SensReq.TargetSensingArea[0]
	now := time.Now().UTC().Truncate(time.Second)
	out := sensingSrvSubs{
		SensReq: sensingSrvReqInfo{SensingType: string(s.SensReq.SensingType), ExtTargetArea: t.TargetArea, AltitudeInfo: t.AltInfo},
		SensRepParam: sensingSrvRepInfo{
			TimeWindow: timeWindow{StartTime: now, StopTime: now.Add(time.Hour)},
			ReportMode: string(s.SensRepParams.RepMode), MaxReportNbr: s.SensRepParams.MaxRepNum,
			EventCondList: s.SensRepParams.EventCondList,
		},
		NotifURI: s.NotifURI, NotifCorrID: s.NotifCorreID,
	}
	if s.SensRepParams.RepInterval != nil {
		ms := interval * 1000
		out.SensRepParam.RepPeriod = &ms
	}
	return out
}

// fromNEF reads a SensingSrvNotif as the Nsenf notification it relays.
func fromNEF(raw []byte) (models.SensingServiceNotification, error) {
	var x sensingSrvNotif
	if err := json.Unmarshal(raw, &x); err != nil {
		return models.SensingServiceNotification{}, err
	}
	n := models.SensingServiceNotification{NotifCorreID: x.NotifCorrID, Cause: x.Cause, TerminationInd: x.TerminationInd}
	if x.ReportIdentifier != "" || len(x.SensingResults) > 0 {
		n.SensingReport = &models.SensingReport{ReportIdentifier: x.ReportIdentifier, SensingResults: x.SensingResults}
	}
	return n, nil
}
