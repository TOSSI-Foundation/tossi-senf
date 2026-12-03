// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nsap

import (
	"fmt"

	"github.com/TOSSI-Foundation/tossi-senf/internal/aper"
)

// Message is a typed NsAP message.
type Message interface {
	// PDU returns the message as a PDU ready to encode.
	PDU() (*PDU, error)
}

// Encode encodes a message.
func Encode(m Message) ([]byte, error) {
	p, err := m.PDU()
	if err != nil {
		return nil, err
	}
	return p.Encode()
}

// builder collects IEs; the first error sticks.
type builder struct {
	ies []IE
	err error
}

func (b *builder) add(id int, c Criticality, f func(*aper.Writer)) {
	if b.err != nil {
		return
	}
	ie, err := newIE(id, c, f)
	if err != nil {
		b.err = fmt.Errorf("nsap: IE %d: %w", id, err)
		return
	}
	b.ies = append(b.ies, ie)
}

func (b *builder) pdu(t PDUType, proc int, c Criticality) (*PDU, error) {
	if b.err != nil {
		return nil, b.err
	}
	return &PDU{Type: t, ProcedureCode: proc, Criticality: c, IEs: b.ies}, nil
}

func measID(id int) func(*aper.Writer) {
	return func(w *aper.Writer) { w.ExtConstrained(int64(id), 1, 65535) }
}

// NsSetupRequest, TS 38.483 9.1.1.1.
type NsSetupRequest struct {
	GNB   GlobalGNBID
	Name  *Name
	Areas []Area    // Supported Area List
	TRPs  []TRPInfo // TOSSI addition
}

// PDU implements Message.
func (m NsSetupRequest) PDU() (*PDU, error) {
	var b builder
	b.add(IDGlobalGNBID, Reject, m.GNB.write)
	if m.Name != nil {
		b.add(IDGNBName, Ignore, m.Name.write)
	}
	if len(m.Areas) > 0 {
		b.add(IDSupportedAreaList, Reject, func(w *aper.Writer) { writeAreaList(w, m.Areas) })
	}
	if len(m.TRPs) > 0 {
		b.add(IDTRPInformationList, Ignore, func(w *aper.Writer) { writeTRPInfoList(w, m.TRPs) })
	}
	return b.pdu(InitiatingMessage, ProcNsSetup, Reject)
}

// NsSetupResponse, 9.1.1.2.
type NsSetupResponse struct{ SenFName Name }

// PDU implements Message.
func (m NsSetupResponse) PDU() (*PDU, error) {
	var b builder
	b.add(IDSenFName, Reject, m.SenFName.write)
	return b.pdu(SuccessfulOutcome, ProcNsSetup, Reject)
}

// NsSetupFailure, 9.1.1.3. TimeToWait is the enumeration index (1 s, 2 s,
// 5 s, 10 s, 20 s, 60 s), -1 when absent.
type NsSetupFailure struct {
	Cause      Cause
	Diag       *CriticalityDiagnostics
	TimeToWait int
}

// TimeToWaitSeconds by index.
var TimeToWaitSeconds = []int{1, 2, 5, 10, 20, 60}

// PDU implements Message.
func (m NsSetupFailure) PDU() (*PDU, error) {
	var b builder
	b.add(IDCause, Ignore, m.Cause.write)
	if m.Diag != nil {
		b.add(IDCriticalityDiagnostics, Ignore, m.Diag.write)
	}
	if m.TimeToWait >= 0 {
		b.add(IDTimeToWait, Ignore, func(w *aper.Writer) { w.Enumerated(m.TimeToWait, 6, true) })
	}
	return b.pdu(UnsuccessfulOutcome, ProcNsSetup, Reject)
}

// RANConfigurationUpdate, 9.1.1.4.
type RANConfigurationUpdate struct {
	Name  *Name
	Areas []Area
	TRPs  []TRPInfo
}

// PDU implements Message.
func (m RANConfigurationUpdate) PDU() (*PDU, error) {
	var b builder
	if m.Name != nil {
		b.add(IDGNBName, Ignore, m.Name.write)
	}
	if len(m.Areas) > 0 {
		b.add(IDSupportedAreaList, Reject, func(w *aper.Writer) { writeAreaList(w, m.Areas) })
	}
	if len(m.TRPs) > 0 {
		b.add(IDTRPInformationList, Ignore, func(w *aper.Writer) { writeTRPInfoList(w, m.TRPs) })
	}
	return b.pdu(InitiatingMessage, ProcRANConfigurationUpdate, Reject)
}

// RANConfigurationUpdateAcknowledge, 9.1.1.5.
type RANConfigurationUpdateAcknowledge struct{ Diag *CriticalityDiagnostics }

// PDU implements Message.
func (m RANConfigurationUpdateAcknowledge) PDU() (*PDU, error) {
	var b builder
	if m.Diag != nil {
		b.add(IDCriticalityDiagnostics, Ignore, m.Diag.write)
	}
	return b.pdu(SuccessfulOutcome, ProcRANConfigurationUpdate, Reject)
}

// RANConfigurationUpdateFailure, 9.1.1.6.
type RANConfigurationUpdateFailure struct {
	Cause Cause
	Diag  *CriticalityDiagnostics
}

// PDU implements Message.
func (m RANConfigurationUpdateFailure) PDU() (*PDU, error) {
	var b builder
	b.add(IDCause, Ignore, m.Cause.write)
	if m.Diag != nil {
		b.add(IDCriticalityDiagnostics, Ignore, m.Diag.write)
	}
	return b.pdu(UnsuccessfulOutcome, ProcRANConfigurationUpdate, Reject)
}

// SensingRequest, 9.1.2.1.
type SensingRequest struct {
	MeasurementID int
	Mode          ReportingMode
	Area          Area
	Type          int // MeasurePoints or MeasureObjects
	Perf          *PerfParams
	TNL           *TNLInfo
}

// PDU implements Message.
func (m SensingRequest) PDU() (*PDU, error) {
	var b builder
	b.add(IDMeasurementID, Reject, measID(m.MeasurementID))
	b.add(IDReportingMode, Reject, m.Mode.write)
	b.add(IDTargetServiceArea, Reject, m.Area.write)
	b.add(IDRequestedMeasurementType, Reject, func(w *aper.Writer) { writeMeasurementType(w, m.Type) })
	if m.Perf != nil {
		b.add(IDSensingPerformanceParams, Ignore, m.Perf.write)
	}
	if m.TNL != nil {
		b.add(IDSenFTNLAssociationAddress, Reject, m.TNL.write)
	}
	return b.pdu(InitiatingMessage, ProcSensingInitiation, Reject)
}

// SensingResponse, 9.1.2.2.
type SensingResponse struct {
	MeasurementID int
	Results       *Results
	Diag          *CriticalityDiagnostics
}

// PDU implements Message.
func (m SensingResponse) PDU() (*PDU, error) {
	var b builder
	b.add(IDMeasurementID, Reject, measID(m.MeasurementID))
	if m.Results != nil {
		b.add(IDMeasurementResults, Reject, m.Results.write)
	}
	if m.Diag != nil {
		b.add(IDCriticalityDiagnostics, Ignore, m.Diag.write)
	}
	return b.pdu(SuccessfulOutcome, ProcSensingInitiation, Reject)
}

// SensingFailure, 9.1.2.3.
type SensingFailure struct {
	MeasurementID int
	Cause         Cause
	Diag          *CriticalityDiagnostics
}

// PDU implements Message.
func (m SensingFailure) PDU() (*PDU, error) {
	var b builder
	b.add(IDMeasurementID, Reject, measID(m.MeasurementID))
	b.add(IDCause, Ignore, m.Cause.write)
	if m.Diag != nil {
		b.add(IDCriticalityDiagnostics, Ignore, m.Diag.write)
	}
	return b.pdu(UnsuccessfulOutcome, ProcSensingInitiation, Reject)
}

// SensingAbort, 9.1.2.4.
type SensingAbort struct{ MeasurementID int }

// PDU implements Message.
func (m SensingAbort) PDU() (*PDU, error) {
	var b builder
	b.add(IDMeasurementID, Reject, measID(m.MeasurementID))
	return b.pdu(InitiatingMessage, ProcSensingAbort, Ignore)
}

// SensingFailureIndication, 9.1.2.5.
type SensingFailureIndication struct {
	MeasurementID int
	Cause         Cause
}

// PDU implements Message.
func (m SensingFailureIndication) PDU() (*PDU, error) {
	var b builder
	b.add(IDMeasurementID, Reject, measID(m.MeasurementID))
	b.add(IDCause, Ignore, m.Cause.write)
	return b.pdu(InitiatingMessage, ProcSensingFailureIndication, Ignore)
}

// SensingModificationRequest, 9.1.2.6.
type SensingModificationRequest struct {
	MeasurementID int
	Area          *Area
	Perf          *PerfParams
}

// PDU implements Message.
func (m SensingModificationRequest) PDU() (*PDU, error) {
	var b builder
	b.add(IDMeasurementID, Reject, measID(m.MeasurementID))
	if m.Area != nil {
		b.add(IDTargetServiceArea, Reject, m.Area.write)
	}
	if m.Perf != nil {
		b.add(IDSensingPerformanceParams, Ignore, m.Perf.write)
	}
	return b.pdu(InitiatingMessage, ProcSensingModification, Reject)
}

// SensingModificationResponse, 9.1.2.7.
type SensingModificationResponse struct {
	MeasurementID int
	Diag          *CriticalityDiagnostics
}

// PDU implements Message.
func (m SensingModificationResponse) PDU() (*PDU, error) {
	var b builder
	b.add(IDMeasurementID, Reject, measID(m.MeasurementID))
	if m.Diag != nil {
		b.add(IDCriticalityDiagnostics, Ignore, m.Diag.write)
	}
	return b.pdu(SuccessfulOutcome, ProcSensingModification, Reject)
}

// SensingModificationFailure, 9.1.2.8 (with the Measurement ID, TOSSI).
type SensingModificationFailure struct {
	MeasurementID int
	Cause         Cause
	Diag          *CriticalityDiagnostics
}

// PDU implements Message.
func (m SensingModificationFailure) PDU() (*PDU, error) {
	var b builder
	b.add(IDMeasurementID, Reject, measID(m.MeasurementID))
	b.add(IDCause, Ignore, m.Cause.write)
	if m.Diag != nil {
		b.add(IDCriticalityDiagnostics, Ignore, m.Diag.write)
	}
	return b.pdu(UnsuccessfulOutcome, ProcSensingModification, Reject)
}

// SensingReport, 9.1.2.9.
type SensingReport struct {
	MeasurementID int
	Results       Results
}

// PDU implements Message.
func (m SensingReport) PDU() (*PDU, error) {
	var b builder
	b.add(IDMeasurementID, Reject, measID(m.MeasurementID))
	b.add(IDMeasurementResults, Reject, m.Results.write)
	return b.pdu(InitiatingMessage, ProcSensingReport, Ignore)
}

// ErrorIndication, 8.2.3: at least the cause or the diagnostics.
type ErrorIndication struct {
	MeasurementID *int
	Cause         *Cause
	Diag          *CriticalityDiagnostics
}

// PDU implements Message.
func (m ErrorIndication) PDU() (*PDU, error) {
	if m.Cause == nil && m.Diag == nil {
		return nil, fmt.Errorf("nsap: error indication needs a cause or diagnostics")
	}
	var b builder
	if m.MeasurementID != nil {
		b.add(IDMeasurementID, Ignore, measID(*m.MeasurementID))
	}
	if m.Cause != nil {
		b.add(IDCause, Ignore, m.Cause.write)
	}
	if m.Diag != nil {
		b.add(IDCriticalityDiagnostics, Ignore, m.Diag.write)
	}
	return b.pdu(InitiatingMessage, ProcErrorIndication, Ignore)
}

// Parse decodes an NsAP PDU into its typed message. An error of type
// *IEError (possibly joined) tells which IEs were missing or not
// understood, for an ERROR INDICATION or failure message. An IE is only
// stored in the message when it decoded completely.
func Parse(raw []byte) (Message, *PDU, error) {
	p, err := Decode(raw)
	if err != nil {
		return nil, nil, err
	}
	d := newIEReader(p)
	m, err := parseMessage(p, d)
	if err != nil {
		return nil, p, err
	}
	if err := d.done(); err != nil {
		return m, p, err
	}
	return m, p, nil
}

// get decodes IE id with read; ok is false when it is absent or could not
// be decoded (the error is recorded by criticality).
func get[T any](d *ieReader, id int, mandatory bool, read func(*aper.Reader) T) (v T, ok bool) {
	ie := d.find(id)
	if ie == nil {
		if mandatory {
			d.errs = append(d.errs, &IEError{ID: id, Missing: true})
		}
		return v, false
	}
	r := aper.NewReader(ie.Value)
	x := read(r)
	if err := r.Err(); err != nil {
		if ie.Criticality == Reject || mandatory {
			d.errs = append(d.errs, &IEError{ID: id, Criticality: ie.Criticality, Err: err})
		}
		return v, false
	}
	return x, true
}

func ptr[T any](v T, ok bool) *T {
	if !ok {
		return nil
	}
	return &v
}

func readMeasurementID(r *aper.Reader) int { return int(r.ExtConstrained(1, 65535)) }

func readTimeToWait(r *aper.Reader) int { return r.Enumerated(6, true) }

func parseMessage(p *PDU, d *ieReader) (Message, error) {
	switch [2]int{p.ProcedureCode, int(p.Type)} {
	case [2]int{ProcNsSetup, int(InitiatingMessage)}:
		var x NsSetupRequest
		x.GNB, _ = get(d, IDGlobalGNBID, true, readGlobalGNBID)
		x.Name = ptr(get(d, IDGNBName, false, readName))
		x.Areas, _ = get(d, IDSupportedAreaList, false, readAreaList)
		x.TRPs, _ = get(d, IDTRPInformationList, false, readTRPInfoList)
		return x, nil
	case [2]int{ProcNsSetup, int(SuccessfulOutcome)}:
		var x NsSetupResponse
		x.SenFName, _ = get(d, IDSenFName, true, readName)
		return x, nil
	case [2]int{ProcNsSetup, int(UnsuccessfulOutcome)}:
		x := NsSetupFailure{TimeToWait: -1}
		x.Cause, _ = get(d, IDCause, true, readCause)
		x.Diag = ptr(get(d, IDCriticalityDiagnostics, false, readCriticalityDiagnostics))
		if t, ok := get(d, IDTimeToWait, false, readTimeToWait); ok {
			x.TimeToWait = t
		}
		return x, nil
	case [2]int{ProcRANConfigurationUpdate, int(InitiatingMessage)}:
		var x RANConfigurationUpdate
		x.Name = ptr(get(d, IDGNBName, false, readName))
		x.Areas, _ = get(d, IDSupportedAreaList, false, readAreaList)
		x.TRPs, _ = get(d, IDTRPInformationList, false, readTRPInfoList)
		return x, nil
	case [2]int{ProcRANConfigurationUpdate, int(SuccessfulOutcome)}:
		return RANConfigurationUpdateAcknowledge{Diag: ptr(get(d, IDCriticalityDiagnostics, false, readCriticalityDiagnostics))}, nil
	case [2]int{ProcRANConfigurationUpdate, int(UnsuccessfulOutcome)}:
		var x RANConfigurationUpdateFailure
		x.Cause, _ = get(d, IDCause, true, readCause)
		x.Diag = ptr(get(d, IDCriticalityDiagnostics, false, readCriticalityDiagnostics))
		return x, nil
	case [2]int{ProcSensingInitiation, int(InitiatingMessage)}:
		var x SensingRequest
		x.MeasurementID, _ = get(d, IDMeasurementID, true, readMeasurementID)
		x.Mode, _ = get(d, IDReportingMode, true, readReportingMode)
		x.Area, _ = get(d, IDTargetServiceArea, true, readArea)
		x.Type, _ = get(d, IDRequestedMeasurementType, true, readMeasurementType)
		x.Perf = ptr(get(d, IDSensingPerformanceParams, false, readPerfParams))
		x.TNL = ptr(get(d, IDSenFTNLAssociationAddress, false, readTNLInfo))
		return x, nil
	case [2]int{ProcSensingInitiation, int(SuccessfulOutcome)}:
		var x SensingResponse
		x.MeasurementID, _ = get(d, IDMeasurementID, true, readMeasurementID)
		x.Results = ptr(get(d, IDMeasurementResults, false, readResults))
		x.Diag = ptr(get(d, IDCriticalityDiagnostics, false, readCriticalityDiagnostics))
		return x, nil
	case [2]int{ProcSensingInitiation, int(UnsuccessfulOutcome)}:
		var x SensingFailure
		x.MeasurementID, _ = get(d, IDMeasurementID, true, readMeasurementID)
		x.Cause, _ = get(d, IDCause, true, readCause)
		x.Diag = ptr(get(d, IDCriticalityDiagnostics, false, readCriticalityDiagnostics))
		return x, nil
	case [2]int{ProcSensingModification, int(InitiatingMessage)}:
		var x SensingModificationRequest
		x.MeasurementID, _ = get(d, IDMeasurementID, true, readMeasurementID)
		x.Area = ptr(get(d, IDTargetServiceArea, false, readArea))
		x.Perf = ptr(get(d, IDSensingPerformanceParams, false, readPerfParams))
		return x, nil
	case [2]int{ProcSensingModification, int(SuccessfulOutcome)}:
		var x SensingModificationResponse
		x.MeasurementID, _ = get(d, IDMeasurementID, true, readMeasurementID)
		x.Diag = ptr(get(d, IDCriticalityDiagnostics, false, readCriticalityDiagnostics))
		return x, nil
	case [2]int{ProcSensingModification, int(UnsuccessfulOutcome)}:
		var x SensingModificationFailure
		x.MeasurementID, _ = get(d, IDMeasurementID, true, readMeasurementID)
		x.Cause, _ = get(d, IDCause, true, readCause)
		x.Diag = ptr(get(d, IDCriticalityDiagnostics, false, readCriticalityDiagnostics))
		return x, nil
	case [2]int{ProcSensingAbort, int(InitiatingMessage)}:
		var x SensingAbort
		x.MeasurementID, _ = get(d, IDMeasurementID, true, readMeasurementID)
		return x, nil
	case [2]int{ProcSensingFailureIndication, int(InitiatingMessage)}:
		var x SensingFailureIndication
		x.MeasurementID, _ = get(d, IDMeasurementID, true, readMeasurementID)
		x.Cause, _ = get(d, IDCause, true, readCause)
		return x, nil
	case [2]int{ProcSensingReport, int(InitiatingMessage)}:
		var x SensingReport
		x.MeasurementID, _ = get(d, IDMeasurementID, true, readMeasurementID)
		x.Results, _ = get(d, IDMeasurementResults, true, readResults)
		return x, nil
	case [2]int{ProcErrorIndication, int(InitiatingMessage)}:
		var x ErrorIndication
		x.MeasurementID = ptr(get(d, IDMeasurementID, false, readMeasurementID))
		x.Cause = ptr(get(d, IDCause, false, readCause))
		x.Diag = ptr(get(d, IDCriticalityDiagnostics, false, readCriticalityDiagnostics))
		if x.Cause == nil && x.Diag == nil {
			// TS 38.483 8.2.3.2: at least one of the two
			return nil, fmt.Errorf("nsap: error indication without cause or diagnostics")
		}
		return x, nil
	}
	return nil, fmt.Errorf("nsap: unknown procedure %d / %d", p.ProcedureCode, p.Type)
}
