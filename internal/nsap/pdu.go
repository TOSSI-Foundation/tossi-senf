// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package nsap encodes and decodes the Ns Application Protocol between the
// gNB and the SenF (TS 38.483 V0.1.0), with the provisional ASN.1 module
// TOSSI-NsAP-Draft (asn1/nsap-draft.asn) until RAN WG3 publishes
// one. A PDU is read into its protocol IEs as raw open types; each message
// then decodes the IEs it knows, and unknown IEs are handled by their
// criticality as in TS 38.413 clause 10.3.4.1.
package nsap

import (
	"errors"
	"fmt"

	"github.com/TOSSI-Foundation/tossi-senf/internal/aper"
)

// PDUType is the NsAP-PDU alternative.
type PDUType int

// PDU types.
const (
	InitiatingMessage PDUType = iota
	SuccessfulOutcome
	UnsuccessfulOutcome
)

// Criticality, TOSSI-NsAP-Draft-CommonDataTypes.
type Criticality int

// Criticalities.
const (
	Reject Criticality = iota
	Ignore
	Notify
)

// Procedure codes (TS 38.483 tables 8.1-1 and 8.1-2, numbered in order).
const (
	ProcNsSetup                  = 0
	ProcRANConfigurationUpdate   = 1
	ProcSensingInitiation        = 2
	ProcSensingModification      = 3
	ProcErrorIndication          = 4
	ProcSensingAbort             = 5
	ProcSensingFailureIndication = 6
	ProcSensingReport            = 7
)

// Protocol IE ids.
const (
	IDCause                     = 0
	IDCriticalityDiagnostics    = 1
	IDGlobalGNBID               = 2
	IDGNBName                   = 3
	IDSupportedAreaList         = 4
	IDSenFName                  = 5
	IDTimeToWait                = 6
	IDMeasurementID             = 7
	IDReportingMode             = 8
	IDTargetServiceArea         = 9
	IDRequestedMeasurementType  = 10
	IDSensingPerformanceParams  = 11
	IDSenFTNLAssociationAddress = 12
	IDMeasurementResults        = 13
	IDTRPInformationList        = 14
	maxProtocolIEs              = 65535
	maxProtocolExtensions       = 65535
)

// IE is a protocol IE with its value encoding.
type IE struct {
	ID          int
	Criticality Criticality
	Value       []byte
}

// PDU is an NsAP PDU.
type PDU struct {
	Type          PDUType
	ProcedureCode int
	Criticality   Criticality
	IEs           []IE
}

// Encode returns the APER encoding.
func (p *PDU) Encode() ([]byte, error) {
	msg, err := aper.Encode(func(w *aper.Writer) {
		w.Bit(false) // no extension additions in the message SEQUENCE
		w.Length(len(p.IEs), 0, maxProtocolIEs)
		for _, ie := range p.IEs {
			writeField(w, ie)
		}
	})
	if err != nil {
		return nil, err
	}
	return aper.Encode(func(w *aper.Writer) {
		w.Bit(false) // root alternative of NsAP-PDU
		w.Constrained(int64(p.Type), 0, 2)
		w.Constrained(int64(p.ProcedureCode), 0, 255)
		w.Enumerated(int(p.Criticality), 3, false)
		w.OpenType(msg)
	})
}

// Decode reads an NsAP PDU.
func Decode(b []byte) (*PDU, error) {
	r := aper.NewReader(b)
	if r.Bit() {
		return nil, errors.New("nsap: PDU type is an unknown extension")
	}
	p := &PDU{Type: PDUType(r.Constrained(0, 2))}
	p.ProcedureCode = int(r.Constrained(0, 255))
	p.Criticality = Criticality(r.Enumerated(3, false))
	msg := r.OpenType()
	if err := r.Err(); err != nil {
		return nil, fmt.Errorf("nsap: PDU header: %w", err)
	}
	mr := aper.NewReader(msg)
	ext := mr.Bit()
	n := mr.Length(0, maxProtocolIEs)
	for i := 0; i < n && mr.Err() == nil; i++ {
		p.IEs = append(p.IEs, readField(mr))
	}
	mr.SkipExtensions(ext)
	if err := mr.Err(); err != nil {
		return nil, fmt.Errorf("nsap: protocol IEs: %w", err)
	}
	return p, nil
}

func writeField(w *aper.Writer, ie IE) {
	w.Constrained(int64(ie.ID), 0, 65535)
	w.Enumerated(int(ie.Criticality), 3, false)
	w.OpenType(ie.Value)
}

func readField(r *aper.Reader) IE {
	return IE{ID: int(r.Constrained(0, 65535)), Criticality: Criticality(r.Enumerated(3, false)), Value: r.OpenType()}
}

// skipExtensionContainer reads past a ProtocolExtensionContainer; no
// extension is defined.
func skipExtensionContainer(r *aper.Reader) {
	n := r.Length(1, maxProtocolExtensions)
	for i := 0; i < n && r.Err() == nil; i++ {
		readField(r)
	}
}

func newIE(id int, c Criticality, f func(*aper.Writer)) (IE, error) {
	v, err := aper.Encode(f)
	return IE{ID: id, Criticality: c, Value: v}, err
}

// IEError is an IE that cannot be understood or is missing (TS 38.413
// clause 10 rules applied to NsAP, TS 38.483 clause 10).
type IEError struct {
	ID          int
	Criticality Criticality
	Missing     bool
	Err         error
}

func (e *IEError) Error() string {
	if e.Missing {
		return fmt.Sprintf("nsap: mandatory IE %d missing", e.ID)
	}
	return fmt.Sprintf("nsap: IE %d not understood: %v", e.ID, e.Err)
}

func (e *IEError) Unwrap() error { return e.Err }

type ieReader struct {
	ies  []IE
	used map[int]bool
	errs []error
}

func newIEReader(p *PDU) *ieReader { return &ieReader{ies: p.IEs, used: map[int]bool{}} }

func (d *ieReader) find(id int) *IE {
	for i := range d.ies {
		if d.ies[i].ID == id {
			d.used[id] = true
			return &d.ies[i]
		}
	}
	return nil
}

func (d *ieReader) done() error {
	for _, ie := range d.ies {
		if !d.used[ie.ID] && ie.Criticality == Reject {
			d.errs = append(d.errs, &IEError{ID: ie.ID, Criticality: Reject, Err: errors.New("unknown IE")})
		}
	}
	return errors.Join(d.errs...)
}
