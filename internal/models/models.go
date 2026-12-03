// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package models holds the JSON types of the Nsenf_SensingService API
// (TS 29.545 v0.3.0 annex A.2) and the TS 29.571, TS 29.572 and TS 29.122
// types it uses. Attribute names are those of the OpenAPI files; units
// follow TS 29.572 6.1.6.3.2 (metres, degrees, km/h).
package models

import "time"

// SensingServiceSubscription, TS 29.545 6.1.6.2.2.
type SensingServiceSubscription struct {
	AfID           string                      `json:"afId,omitempty"`
	NotifURI       string                      `json:"notifUri"`
	NotifCorreID   string                      `json:"notifCorreId"`
	SensReq        *SensingServiceRequirements `json:"sensReq,omitempty"`
	SensRepParams  *SensingReportingParams     `json:"sensRepParams,omitempty"`
	SensPerfParams *SensingPerfParams          `json:"sensPerfParams,omitempty"`
}

// SensingServiceRequirements, TS 29.545 6.1.6.2.4.
type SensingServiceRequirements struct {
	SensingType       SensingType         `json:"sensingType,omitempty"`
	TargetSensingArea []TargetSensingArea `json:"targetSensingArea,omitempty"`
}

// SensingReportingParams, TS 29.545 6.1.6.2.5.
type SensingReportingParams struct {
	TimeWindow      *TimeWindow             `json:"timeWindow,omitempty"`
	RepMode         NotificationMethod      `json:"repMode,omitempty"`
	ExpectedRepTime *time.Time              `json:"expectedRepTime,omitempty"`
	RepInterval     *int                    `json:"repInterval,omitempty"` // DurationSec
	MaxRepNum       *int                    `json:"maxRepNum,omitempty"`   // Uinteger
	EventCondList   []SensingEventCondition `json:"eventCondList,omitempty"`
}

// TargetSensingArea, TS 29.545 6.1.6.2.6.
type TargetSensingArea struct {
	TargetArea GeographicArea        `json:"targetArea"`
	AltInfo    *SensingAltitudeRange `json:"altInfo,omitempty"`
}

// SensingEventCondition, TS 29.545 6.1.6.2.10.
type SensingEventCondition struct {
	EventType SensingEvent             `json:"eventType"`
	EventInfo *SensingEventInformation `json:"eventInfo,omitempty"`
}

// SensingEventInformation, TS 29.545 6.1.6.2.11.
type SensingEventInformation struct {
	ReqTime       *time.Time `json:"reqTime,omitempty"`
	NumObjThrUp   *int       `json:"numObjThrUp,omitempty"`
	NumObjThrDown *int       `json:"numObjThrDown,omitempty"`
}

// SensingServiceNotification, TS 29.545 6.1.6.2.3.
type SensingServiceNotification struct {
	NotifCorreID   string         `json:"notifCorreId"`
	SensingReport  *SensingReport `json:"sensingReport,omitempty"`
	Cause          FailTermCause  `json:"cause,omitempty"`
	TerminationInd bool           `json:"terminationInd,omitempty"` // only true is allowed
}

// SensingReport, TS 29.545 6.1.6.2.12.
type SensingReport struct {
	ReportIdentifier string             `json:"reportIdentifier"`
	SensingResults   []SensingResult    `json:"sensingResults"`
	RepSensPerfParam *SensingPerfParams `json:"repSensPerfParam,omitempty"`
}

// SensingResult, TS 29.545 6.1.6.2.13.
type SensingResult struct {
	ObjID      string            `json:"objId,omitempty"`
	LocInfo    *GeographicArea   `json:"locInfo,omitempty"`
	DetectTime *time.Time        `json:"detectTime,omitempty"`
	Velocity   *VelocityEstimate `json:"velocity,omitempty"`
}

// ProblemDetailsSensingService, TS 29.545 6.1.6.2.7: ProblemDetails with
// the suggested values of 6.1.6.2.8.
type ProblemDetailsSensingService struct {
	ProblemDetails
	SuggSensInfo *SuggestedSensingInfo `json:"suggSensInfo,omitempty"`
}

// SuggestedSensingInfo, TS 29.545 6.1.6.2.9.
type SuggestedSensingInfo struct {
	SuggTargetAreas []TargetSensingArea `json:"suggTargetAreas,omitempty"`
	SuggTimeWindow  *TimeWindow         `json:"suggTimeWindow,omitempty"`
	SuggSensingType SensingType         `json:"suggSensingType,omitempty"`
}

// FailTermCause, TS 29.545 6.1.6.3.3; also the application error causes of
// table 6.1.7.3-1.
type FailTermCause string

// Causes.
const (
	CauseNotAuthorized    FailTermCause = "SENSING_NOT_AUTHORIZED"
	CauseAreaNotServable  FailTermCause = "TARGET_AREA_NOT_SERVABLE"
	CauseTypeNotSupported FailTermCause = "SENSING_TYPE_NOT_SUPPORTED"
	CauseTimeNotAllowed   FailTermCause = "SENSING_TIME_NOT_ALLOWED"
	CauseUnspecified      FailTermCause = "UNSPECIFIED"
	CauseNoAvailableSenE  FailTermCause = "NO_AVAILABLE_SENE" // application error only
)

// SensingType, TS 29.571 5.13.4.1.
type SensingType string

// Sensing types.
const (
	ObjectDetection SensingType = "OBJECT_DETECTION"
	ObjectTracking  SensingType = "OBJECT_TRACKING"
)

// NotificationMethod, TS 29.571 5.13.4.2.
type NotificationMethod string

// Notification methods.
const (
	Periodic     NotificationMethod = "PERIODIC"
	OneTime      NotificationMethod = "ONE_TIME"
	EventTrigger NotificationMethod = "EVENT_TRIGGER"
)

// SensingEvent is referenced by TS 29.545 v0.3.0 from TS 29.571, which
// does not define it yet (v20.1.0). TIME_REACHED and
// AERIAL_OBJECT_COUNT_EXCEEDED are the names used in TS 29.545 6.1.6.2.11;
// the others are provisional TOSSI names for the remaining conditions of
// TS 23.137 table 5.4.2-1, evaluated against the subscription's target
// sensing area and altitude range.
type SensingEvent string

// Sensing events.
const (
	EventTimeReached         SensingEvent = "TIME_REACHED"
	EventObjectCountExceeded SensingEvent = "AERIAL_OBJECT_COUNT_EXCEEDED"
	EventObjectEntering      SensingEvent = "OBJECT_ENTERING_AREA"    // provisional
	EventObjectLeaving       SensingEvent = "OBJECT_LEAVING_AREA"     // provisional
	EventAltitudeEntering    SensingEvent = "ALTITUDE_ENTERING_RANGE" // provisional
	EventAltitudeLeaving     SensingEvent = "ALTITUDE_LEAVING_RANGE"  // provisional
)

// SensingPerfParams, TS 29.571 5.13.5.1.
type SensingPerfParams struct {
	AccPositioningEst *AccuracyPositioningEstimate `json:"accPositioningEst,omitempty"`
	AccVelocityEst    *AccuracyVelocityEstimate    `json:"accVelocityEst,omitempty"`
	MissDetectProb    *float64                     `json:"missDetectProb,omitempty"`
	FalseAlarmProb    *float64                     `json:"falseAlarmProb,omitempty"`
}

// AccuracyPositioningEstimate, TS 29.571 5.13.5.3 (metres).
type AccuracyPositioningEstimate struct {
	HorizontalAcc *float64 `json:"horizontalAcc,omitempty"`
	VerticalAcc   *float64 `json:"verticalAcc,omitempty"`
	RangeResol    *float64 `json:"rangeResol,omitempty"`
}

// AccuracyVelocityEstimate, TS 29.571 5.13.5.4 (m/s).
type AccuracyVelocityEstimate struct {
	VelocityAcc   *float64 `json:"velocityAcc,omitempty"`
	VelocityResol *float64 `json:"velocityResol,omitempty"`
}

// SensingAltitudeRange, TS 29.571 5.13.5.2 (metres; minAltitude default 0).
type SensingAltitudeRange struct {
	MaxAltitude float64  `json:"maxAltitude"`
	MinAltitude *float64 `json:"minAltitude,omitempty"`
}

// TimeWindow, TS 29.122.
type TimeWindow struct {
	StartTime time.Time `json:"startTime"`
	StopTime  time.Time `json:"stopTime"`
}

// GeographicArea is the TS 29.572 GeographicArea union, discriminated by
// "shape". Only the attributes of the shape in use are set.
type GeographicArea struct {
	Shape               SupportedGADShape         `json:"shape"`
	Point               *GeographicalCoordinates  `json:"point,omitempty"`
	PointList           []GeographicalCoordinates `json:"pointList,omitempty"`
	Uncertainty         *float64                  `json:"uncertainty,omitempty"`
	UncertaintyEllipse  *UncertaintyEllipse       `json:"uncertaintyEllipse,omitempty"`
	Altitude            *float64                  `json:"altitude,omitempty"`
	UncertaintyAltitude *float64                  `json:"uncertaintyAltitude,omitempty"`
	Confidence          *int                      `json:"confidence,omitempty"`
	VConfidence         *int                      `json:"vConfidence,omitempty"`
	InnerRadius         *int                      `json:"innerRadius,omitempty"`
	UncertaintyRadius   *float64                  `json:"uncertaintyRadius,omitempty"`
	OffsetAngle         *int                      `json:"offsetAngle,omitempty"`
	IncludedAngle       *int                      `json:"includedAngle,omitempty"`
}

// SupportedGADShape, TS 29.572 SupportedGADShapes.
type SupportedGADShape string

// GAD shapes.
const (
	ShapePoint                    SupportedGADShape = "POINT"
	ShapePointUncertaintyCircle   SupportedGADShape = "POINT_UNCERTAINTY_CIRCLE"
	ShapePointUncertaintyEllipse  SupportedGADShape = "POINT_UNCERTAINTY_ELLIPSE"
	ShapePolygon                  SupportedGADShape = "POLYGON"
	ShapePointAltitude            SupportedGADShape = "POINT_ALTITUDE"
	ShapePointAltitudeUncertainty SupportedGADShape = "POINT_ALTITUDE_UNCERTAINTY"
	ShapeEllipsoidArc             SupportedGADShape = "ELLIPSOID_ARC"
)

// GeographicalCoordinates, TS 29.572 (degrees).
type GeographicalCoordinates struct {
	Lon float64 `json:"lon"`
	Lat float64 `json:"lat"`
}

// UncertaintyEllipse, TS 29.572: semi axes in metres, orientation in whole
// degrees 0..180 clockwise from North.
type UncertaintyEllipse struct {
	SemiMajor        float64 `json:"semiMajor"`
	SemiMinor        float64 `json:"semiMinor"`
	OrientationMajor int     `json:"orientationMajor"`
}

// VelocityEstimate is the TS 29.572 VelocityEstimate union; the form is
// given by which attributes are present. Speeds in km/h, bearing in whole
// degrees clockwise from North.
type VelocityEstimate struct {
	HSpeed       float64           `json:"hSpeed"`
	Bearing      int               `json:"bearing"`
	VSpeed       *float64          `json:"vSpeed,omitempty"`
	VDirection   VerticalDirection `json:"vDirection,omitempty"`
	HUncertainty *float64          `json:"hUncertainty,omitempty"`
	VUncertainty *float64          `json:"vUncertainty,omitempty"`
}

// VerticalDirection, TS 29.572.
type VerticalDirection string

// Vertical directions.
const (
	Upward   VerticalDirection = "UPWARD"
	Downward VerticalDirection = "DOWNWARD"
)

// ProblemDetails, TS 29.571 (the attributes the SenF uses).
type ProblemDetails struct {
	Type          string         `json:"type,omitempty"`
	Title         string         `json:"title,omitempty"`
	Status        int            `json:"status,omitempty"`
	Detail        string         `json:"detail,omitempty"`
	Instance      string         `json:"instance,omitempty"`
	Cause         string         `json:"cause,omitempty"`
	InvalidParams []InvalidParam `json:"invalidParams,omitempty"`
}

// InvalidParam, TS 29.571.
type InvalidParam struct {
	Param  string `json:"param"`
	Reason string `json:"reason,omitempty"`
}

// PatchItem, TS 29.571 (IETF RFC 6902 operation).
type PatchItem struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	From  string `json:"from,omitempty"`
	Value any    `json:"value,omitempty"`
}

// PatchResult, TS 29.571.
type PatchResult struct {
	Report []ReportItem `json:"report"`
}

// ReportItem, TS 29.571.
type ReportItem struct {
	Path   string `json:"path"`
	Reason string `json:"reason,omitempty"`
}

// PlmnID, TS 29.571 5.4.4.3.
type PlmnID struct {
	Mcc string `json:"mcc"`
	Mnc string `json:"mnc"`
}
