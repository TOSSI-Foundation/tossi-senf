// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nsap

import (
	"errors"
	"fmt"

	"github.com/TOSSI-Foundation/tossi-senf/internal/aper"
)

// Limits of TOSSI-NsAP-Draft-Constants.
const (
	maxnoofAreas      = 16
	maxnoofTRPs       = 64
	maxnoofAPs        = 8
	maxnoofPoints     = 256
	maxnoofObjects    = 64
	maxnoofObjectSets = 8
	maxnoofErrors     = 256
	maxnoofTriggers   = 8
)

var errChoiceExtension = errors.New("nsap: unknown CHOICE extension")

// seqStart writes the extension bit (none) and the presence bits of a
// SEQUENCE with an extension marker.
func seqStart(w *aper.Writer, present ...bool) {
	w.Bit(false)
	for _, p := range present {
		w.Bit(p)
	}
}

// seqRead reads them; ext tells whether extension additions follow.
func seqRead(r *aper.Reader, n int) (ext bool, present []bool) {
	ext = r.Bit()
	present = make([]bool, n)
	for i := range present {
		present[i] = r.Bit()
	}
	return ext, present
}

// seqEnd reads past the iE-Extensions (if present) and extension
// additions of a SEQUENCE.
func seqEnd(r *aper.Reader, ext, iEExt bool) {
	if iEExt {
		skipExtensionContainer(r)
	}
	r.SkipExtensions(ext)
}

// GlobalGNBID is the Global gNB ID (TS 38.483 9.2.1.6).
type GlobalGNBID struct {
	PLMN [3]byte
	ID   uint32 // the Bits leftmost bits of the NR cell identity
	Bits int    // 22..32
}

func (g GlobalGNBID) write(w *aper.Writer) {
	seqStart(w, false)
	w.OctetString(g.PLMN[:], 3, 3)
	w.Constrained(0, 0, 1) // gNB-ID alternative
	id := g.ID << (32 - g.Bits)
	w.BitString([]byte{byte(id >> 24), byte(id >> 16), byte(id >> 8), byte(id)}, g.Bits, 22, 32, false)
}

func readGlobalGNBID(r *aper.Reader) GlobalGNBID {
	ext, p := seqRead(r, 1)
	var g GlobalGNBID
	copy(g.PLMN[:], r.OctetString(3, 3))
	if r.Constrained(0, 1) != 0 {
		r.Fail(errChoiceExtension)
		return g
	}
	b, n := r.BitString(22, 32, false)
	if len(b) == (n+7)/8 && n >= 22 {
		var v uint32
		for _, o := range b {
			v = v<<8 | uint32(o)
		}
		v <<= 8 * (4 - uint(len(b)))
		g.ID, g.Bits = v>>(32-uint(n)), n
	}
	seqEnd(r, ext, p[0])
	return g
}

// Name is the gNB Name or SenF Name (9.2.1.7, 9.2.1.8): any of three forms.
type Name struct {
	Visible, UTF8, Printable string
}

func (n Name) write(w *aper.Writer) {
	seqStart(w, n.Visible != "", n.UTF8 != "", n.Printable != "", false)
	if n.Visible != "" {
		w.KnownMultiplierString(n.Visible, aper.Visible, 1, 150, true)
	}
	if n.UTF8 != "" {
		w.UTF8String(n.UTF8)
	}
	if n.Printable != "" {
		w.KnownMultiplierString(n.Printable, aper.Printable, 1, 150, true)
	}
}

func readName(r *aper.Reader) Name {
	ext, p := seqRead(r, 4)
	var n Name
	if p[0] {
		n.Visible = r.KnownMultiplierString(aper.Visible, 1, 150, true)
	}
	if p[1] {
		n.UTF8 = r.UTF8String()
	}
	if p[2] {
		n.Printable = r.KnownMultiplierString(aper.Printable, 1, 150, true)
	}
	seqEnd(r, ext, p[3])
	return n
}

// String returns the first form present.
func (n Name) String() string {
	for _, s := range []string{n.Printable, n.Visible, n.UTF8} {
		if s != "" {
			return s
		}
	}
	return ""
}

// Area is a Sensing Area (9.2.1.5): areaCoordinates as in
// areaCoordinates-r19 (TS 38.331): a TS 23.032 polygon, or a TS 23.032
// reference point with a radius in 50 m steps; and an altitude range.
type Area struct {
	Polygon  []byte // TS 23.032 7.3.4 octets, or nil
	Circle   *Circle
	Altitude *AltitudeRange
}

// Circle is a circular area.
type Circle struct {
	Reference []byte // TS 23.032 7.3.1 ellipsoid point octets
	Radius    int    // 50 m steps, 1..65535
}

// AltitudeRange is the Sensing Area Altitude (9.2.1.11), metres.
type AltitudeRange struct{ Higher, Lower int }

func (a Area) write(w *aper.Writer) {
	seqStart(w, a.Altitude != nil, false)
	switch {
	case a.Polygon != nil:
		w.Constrained(0, 0, 2)
		w.OctetString(a.Polygon, 0, -1)
	case a.Circle != nil:
		w.Constrained(1, 0, 2)
		seqStart(w, false)
		w.OctetString(a.Circle.Reference, 0, -1)
		w.Constrained(int64(a.Circle.Radius), 1, 65535)
	default:
		w.Fail(errors.New("nsap: area without coordinates"))
	}
	if h := a.Altitude; h != nil {
		seqStart(w, false)
		w.ExtConstrained(int64(h.Higher), -450, 10000)
		w.ExtConstrained(int64(h.Lower), -450, 10000)
	}
}

func readArea(r *aper.Reader) Area {
	ext, p := seqRead(r, 2)
	var a Area
	switch r.Constrained(0, 2) {
	case 0:
		a.Polygon = r.OctetString(0, -1)
	case 1:
		cext, cp := seqRead(r, 1)
		c := Circle{Reference: r.OctetString(0, -1), Radius: int(r.Constrained(1, 65535))}
		seqEnd(r, cext, cp[0])
		a.Circle = &c
	default:
		r.Fail(errChoiceExtension)
		return a
	}
	if p[0] {
		hext, hp := seqRead(r, 1)
		h := AltitudeRange{Higher: int(r.ExtConstrained(-450, 10000)), Lower: int(r.ExtConstrained(-450, 10000))}
		seqEnd(r, hext, hp[0])
		a.Altitude = &h
	}
	seqEnd(r, ext, p[1])
	return a
}

func writeAreaList(w *aper.Writer, as []Area) {
	w.Length(len(as), 1, maxnoofAreas)
	for _, a := range as {
		a.write(w)
	}
}

func readAreaList(r *aper.Reader) []Area {
	n := r.Length(1, maxnoofAreas)
	out := make([]Area, 0, n)
	for i := 0; i < n && r.Err() == nil; i++ {
		out = append(out, readArea(r))
	}
	return out
}

// TRPInfo is a TRP information item (TOSSI addition, TR 38.765 5.3).
type TRPInfo struct {
	ID int
	// Position is the gAD alternative of TRPPosition: TS 23.032 7.3.5
	// ellipsoid point with altitude octets; used when HA is nil.
	Position []byte
	// HA is the highAccuracy alternative (TS 38.455 9.2.49).
	HA  *HAPosition
	LCS *LCS
	// UnambiguousVr is the unambiguous radial velocity interval in
	// 0.01 m/s, 0 when not given.
	UnambiguousVr int
}

// HAPosition is NGRANHighAccuracyAccessPointPosition (TS 38.455 9.2.49):
// the numbers of TS 23.032 6.1a, 6.2a and 6.3a (see internal/gad).
type HAPosition struct {
	Lat, Lon, Alt                            int32
	SemiMajor, SemiMinor, Orientation, HConf int
	UncAlt, VConf                            int
}

func writeHAPosition(w *aper.Writer, p HAPosition) {
	seqStart(w, false)
	w.Constrained(int64(p.Lat), -2147483648, 2147483647)
	w.Constrained(int64(p.Lon), -2147483648, 2147483647)
	w.Constrained(int64(p.Alt), -64000, 1280000)
	w.Constrained(int64(p.SemiMajor), 0, 255)
	w.Constrained(int64(p.SemiMinor), 0, 255)
	w.Constrained(int64(p.Orientation), 0, 179)
	w.Constrained(int64(p.HConf), 0, 100)
	w.Constrained(int64(p.UncAlt), 0, 255)
	w.Constrained(int64(p.VConf), 0, 100)
}

func readHAPosition(r *aper.Reader) HAPosition {
	ext, p := seqRead(r, 1)
	h := HAPosition{
		Lat: int32(r.Constrained(-2147483648, 2147483647)), Lon: int32(r.Constrained(-2147483648, 2147483647)),
		Alt: int32(r.Constrained(-64000, 1280000)), SemiMajor: int(r.Constrained(0, 255)), SemiMinor: int(r.Constrained(0, 255)),
		Orientation: int(r.Constrained(0, 179)), HConf: int(r.Constrained(0, 100)), UncAlt: int(r.Constrained(0, 255)),
		VConf: int(r.Constrained(0, 100)),
	}
	seqEnd(r, ext, p[0])
	return h
}

// LCS is the LCS to GCS rotation, 0.1 degree (TS 38.901 7.1.3).
type LCS struct{ Bearing, Downtilt, Slant int }

func writeTRPInfoList(w *aper.Writer, ts []TRPInfo) {
	w.Length(len(ts), 1, maxnoofTRPs)
	for _, t := range ts {
		seqStart(w, t.LCS != nil, t.UnambiguousVr > 0, false)
		w.ExtConstrained(int64(t.ID), 1, 65535)
		// TRPPosition CHOICE: gAD, highAccuracy, choice-Extension
		if t.HA != nil {
			w.Constrained(1, 0, 2)
			writeHAPosition(w, *t.HA)
		} else {
			w.Constrained(0, 0, 2)
			w.OctetString(t.Position, 0, -1)
		}
		if l := t.LCS; l != nil {
			seqStart(w, false)
			w.Constrained(int64(l.Bearing), 0, 3599)
			w.Constrained(int64(l.Downtilt), 0, 3599)
			w.Constrained(int64(l.Slant), 0, 3599)
		}
		if t.UnambiguousVr > 0 {
			w.Constrained(int64(t.UnambiguousVr), 1, 1000000)
		}
	}
}

func readTRPInfoList(r *aper.Reader) []TRPInfo {
	n := r.Length(1, maxnoofTRPs)
	out := make([]TRPInfo, 0, n)
	for i := 0; i < n && r.Err() == nil; i++ {
		ext, p := seqRead(r, 3)
		t := TRPInfo{ID: int(r.ExtConstrained(1, 65535))}
		switch r.Constrained(0, 2) {
		case 0:
			t.Position = r.OctetString(0, -1)
		case 1:
			h := readHAPosition(r)
			t.HA = &h
		default:
			r.Fail(errChoiceExtension)
			return out
		}
		if p[0] {
			lext, lp := seqRead(r, 1)
			t.LCS = &LCS{Bearing: int(r.Constrained(0, 3599)), Downtilt: int(r.Constrained(0, 3599)), Slant: int(r.Constrained(0, 3599))}
			seqEnd(r, lext, lp[0])
		}
		if p[1] {
			t.UnambiguousVr = int(r.Constrained(1, 1000000))
		}
		seqEnd(r, ext, p[2])
		out = append(out, t)
	}
	return out
}

// Cause groups.
const (
	CauseRadioNetwork = iota
	CauseTransport
	CauseProtocol
	CauseMisc
)

// Radio network causes (TOSSI values).
const (
	RadioUnspecified = iota
	RadioRequestedAreaNotSupported
	RadioSensingNotSupported
	RadioMeasurementTypeNotSupported
	RadioInsufficientResources
	RadioUnknownMeasurementID
	RadioMeasurementStoppedByGNB
)

// Protocol causes (as NGAP).
const (
	ProtoTransferSyntaxError = iota
	ProtoAbstractSyntaxErrorReject
	ProtoAbstractSyntaxErrorIgnoreAndNotify
	ProtoMessageNotCompatibleWithState
	ProtoSemanticError
	ProtoAbstractSyntaxErrorFalselyConstructed
	ProtoUnspecified
)

// Cause is the Cause IE: a group and a value in that group.
type Cause struct{ Group, Value int }

var causeRoots = [4]int{7, 2, 7, 4}

func (c Cause) write(w *aper.Writer) {
	if c.Group < 0 || c.Group > 3 {
		w.Fail(fmt.Errorf("nsap: cause group %d", c.Group))
		return
	}
	w.Constrained(int64(c.Group), 0, 4)
	w.Enumerated(c.Value, causeRoots[c.Group], true)
}

func readCause(r *aper.Reader) Cause {
	g := int(r.Constrained(0, 4))
	if g == 4 {
		r.Fail(errChoiceExtension)
		return Cause{}
	}
	return Cause{Group: g, Value: r.Enumerated(causeRoots[g], true)}
}

const unspecified = "unspecified"

// causeNames are the enumeration names of the cause groups.
var causeNames = [4][]string{
	{
		unspecified, "requested-area-not-supported", "sensing-not-supported", "requested-measurement-type-not-supported",
		"insufficient-resources", "unknown-measurement-id", "measurement-stopped-by-gnb",
	},
	{"transport-resource-unavailable", unspecified},
	{
		"transfer-syntax-error", "abstract-syntax-error-reject", "abstract-syntax-error-ignore-and-notify",
		"message-not-compatible-with-receiver-state", "semantic-error", "abstract-syntax-error-falsely-constructed-message", unspecified,
	},
	{"control-processing-overload", "hardware-failure", "om-intervention", unspecified},
}

func (c Cause) String() string {
	names := causeNames
	groups := []string{"radioNetwork", "transport", "protocol", "misc"}
	if c.Group >= 0 && c.Group < 4 && c.Value >= 0 && c.Value < len(names[c.Group]) {
		return groups[c.Group] + ":" + names[c.Group][c.Value]
	}
	return fmt.Sprintf("cause(%d,%d)", c.Group, c.Value)
}

// CriticalityDiagnostics (9.2.1.3), the parts the SenF sends and reads.
type CriticalityDiagnostics struct {
	ProcedureCode *int
	Triggering    *int // 0 initiating, 1 successful, 2 unsuccessful
	Criticality   *Criticality
	IEs           []IEDiagnostic
}

// IEDiagnostic is one item of the IE list: missing or not understood.
type IEDiagnostic struct {
	Criticality Criticality
	ID          int
	Missing     bool
}

func (c CriticalityDiagnostics) write(w *aper.Writer) {
	seqStart(w, c.ProcedureCode != nil, c.Triggering != nil, c.Criticality != nil, len(c.IEs) > 0, false)
	if c.ProcedureCode != nil {
		w.Constrained(int64(*c.ProcedureCode), 0, 255)
	}
	if c.Triggering != nil {
		w.Enumerated(*c.Triggering, 3, false)
	}
	if c.Criticality != nil {
		w.Enumerated(int(*c.Criticality), 3, false)
	}
	if len(c.IEs) > 0 {
		w.Length(len(c.IEs), 1, maxnoofErrors)
		for _, d := range c.IEs {
			seqStart(w, false)
			w.Enumerated(int(d.Criticality), 3, false)
			w.Constrained(int64(d.ID), 0, 65535)
			t := 0
			if d.Missing {
				t = 1
			}
			w.Enumerated(t, 2, true)
		}
	}
}

func readCriticalityDiagnostics(r *aper.Reader) CriticalityDiagnostics {
	ext, p := seqRead(r, 5)
	var c CriticalityDiagnostics
	if p[0] {
		v := int(r.Constrained(0, 255))
		c.ProcedureCode = &v
	}
	if p[1] {
		v := r.Enumerated(3, false)
		c.Triggering = &v
	}
	if p[2] {
		v := Criticality(r.Enumerated(3, false))
		c.Criticality = &v
	}
	if p[3] {
		n := r.Length(1, maxnoofErrors)
		for i := 0; i < n && r.Err() == nil; i++ {
			iext, ip := seqRead(r, 1)
			d := IEDiagnostic{Criticality: Criticality(r.Enumerated(3, false)), ID: int(r.Constrained(0, 65535))}
			d.Missing = r.Enumerated(2, true) == 1
			seqEnd(r, iext, ip[0])
			c.IEs = append(c.IEs, d)
		}
	}
	seqEnd(r, ext, p[4])
	return c
}

// Reporting mode kinds (9.2.1.12).
const (
	ReportOneTime = iota
	ReportPeriodic
	ReportEventTriggered
)

// Reporting intervals of the Periodic alternative, in ms by index.
var ReportingIntervals = []int{120, 240, 480, 1024, 2048}

// ReportingMode is the Reporting Mode IE.
type ReportingMode struct {
	Kind     int
	Interval int   // index into ReportingIntervals (periodic)
	Triggers []int // event trigger conditions: 0 object-detected, 1 object-lost
}

func (m ReportingMode) write(w *aper.Writer) {
	w.Constrained(int64(m.Kind), 0, 3)
	switch m.Kind {
	case ReportOneTime:
		seqStart(w, false)
	case ReportPeriodic:
		seqStart(w, false)
		w.Enumerated(m.Interval, 5, true)
	case ReportEventTriggered:
		seqStart(w, false)
		w.Length(len(m.Triggers), 1, maxnoofTriggers)
		for _, t := range m.Triggers {
			seqStart(w, false)
			w.Enumerated(t, 2, true)
		}
	default:
		w.Fail(fmt.Errorf("nsap: reporting mode %d", m.Kind))
	}
}

func readReportingMode(r *aper.Reader) ReportingMode {
	m := ReportingMode{Kind: int(r.Constrained(0, 3))}
	switch m.Kind {
	case ReportOneTime:
		ext, p := seqRead(r, 1)
		seqEnd(r, ext, p[0])
	case ReportPeriodic:
		ext, p := seqRead(r, 1)
		m.Interval = r.Enumerated(5, true)
		seqEnd(r, ext, p[0])
	case ReportEventTriggered:
		ext, p := seqRead(r, 1)
		n := r.Length(1, maxnoofTriggers)
		for i := 0; i < n && r.Err() == nil; i++ {
			text, tp := seqRead(r, 1)
			m.Triggers = append(m.Triggers, r.Enumerated(2, true))
			seqEnd(r, text, tp[0])
		}
		seqEnd(r, ext, p[0])
	default:
		r.Fail(errChoiceExtension)
	}
	return m
}

// Requested measurement types (9.1.2.1).
const (
	MeasurePoints  = 0
	MeasureObjects = 1
)

func writeMeasurementType(w *aper.Writer, t int) {
	w.Constrained(int64(t), 0, 2)
	seqStart(w, false)
}

func readMeasurementType(r *aper.Reader) int {
	t := int(r.Constrained(0, 2))
	if t == 2 {
		r.Fail(errChoiceExtension)
		return t
	}
	ext, p := seqRead(r, 1)
	seqEnd(r, ext, p[0])
	return t
}

// PerfParams is the Sensing Performance Parameters IE (9.2.1.4); each
// value is the index in its enumeration, -1 when absent.
type PerfParams struct {
	HorizontalAcc, VerticalAcc, VelocityHAcc, VelocityVAcc, MissedDetection, FalseAlarm int
}

// Enumerations of 9.2.1.4, by index.
var (
	PerfHorizontalAcc = []float64{0.5, 1, 2, 10}   // m
	PerfVerticalAcc   = []float64{0.5, 1, 5, 10}   // m
	PerfVelocityHAcc  = []float64{0.1, 1, 1.5, 15} // m/s
	PerfVelocityVAcc  = []float64{1, 1.5}          // m/s
	PerfMissed        = []float64{0.1, 1, 2, 5}    // %
	PerfFalseAlarm    = []float64{2, 3, 5}         // %
)

var perfRoots = [6]int{4, 4, 4, 2, 4, 3}

// NoPerf is a PerfParams with every value absent.
var NoPerf = PerfParams{-1, -1, -1, -1, -1, -1}

func (p PerfParams) values() [6]int {
	return [6]int{p.HorizontalAcc, p.VerticalAcc, p.VelocityHAcc, p.VelocityVAcc, p.MissedDetection, p.FalseAlarm}
}

func (p PerfParams) write(w *aper.Writer) {
	v := p.values()
	pres := make([]bool, 7)
	for i, x := range v {
		pres[i] = x >= 0
	}
	seqStart(w, pres...)
	for i, x := range v {
		if x >= 0 {
			w.Enumerated(x, perfRoots[i], true)
		}
	}
}

func readPerfParams(r *aper.Reader) PerfParams {
	ext, p := seqRead(r, 7)
	var v [6]int
	for i := range v {
		v[i] = -1
		if p[i] {
			v[i] = r.Enumerated(perfRoots[i], true)
		}
	}
	seqEnd(r, ext, p[6])
	return PerfParams{v[0], v[1], v[2], v[3], v[4], v[5]}
}

// TNLInfo is the Transport Layer Information (9.2.2.1).
type TNLInfo struct {
	Address []byte // IPv4 (4 octets) or IPv6 (16 octets)
	Port    uint16
}

func (t TNLInfo) write(w *aper.Writer) {
	seqStart(w, false)
	w.BitString(t.Address, 8*len(t.Address), 1, 160, true)
	w.OctetString([]byte{byte(t.Port >> 8), byte(t.Port)}, 2, 2)
}

func readTNLInfo(r *aper.Reader) TNLInfo {
	ext, p := seqRead(r, 1)
	b, _ := r.BitString(1, 160, true)
	port := r.OctetString(2, 2)
	var t TNLInfo
	t.Address = b
	if len(port) == 2 {
		t.Port = uint16(port[0])<<8 | uint16(port[1])
	}
	seqEnd(r, ext, p[0])
	return t
}

// TimeStamp (9.2.1.17) with the absolute time of the NRPPa TimeStamp.
type TimeStamp struct {
	SFN  int // 0..1023
	SCS  int // slot index alternative: 0 15 kHz, 1 30, 2 60, 3 120 kHz
	Slot int
	NTP  *uint64 // RFC 5905 64 bit time, optional
}

var slotMax = [4]int64{9, 19, 39, 79}

func (t TimeStamp) write(w *aper.Writer) {
	seqStart(w, t.NTP != nil, false)
	w.Constrained(int64(t.SFN), 0, 1023)
	if t.SCS < 0 || t.SCS > 3 {
		w.Fail(fmt.Errorf("nsap: SCS index %d", t.SCS))
		return
	}
	w.Constrained(int64(t.SCS), 0, 4)
	w.Constrained(int64(t.Slot), 0, slotMax[t.SCS])
	if t.NTP != nil {
		v := *t.NTP
		w.BitString([]byte{byte(v >> 56), byte(v >> 48), byte(v >> 40), byte(v >> 32), byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}, 64, 64, 64, false)
	}
}

func readTimeStamp(r *aper.Reader) TimeStamp {
	ext, p := seqRead(r, 2)
	t := TimeStamp{SFN: int(r.Constrained(0, 1023)), SCS: int(r.Constrained(0, 4))}
	if t.SCS == 4 {
		r.Fail(errChoiceExtension)
		return t
	}
	t.Slot = int(r.Constrained(0, slotMax[t.SCS]))
	if p[0] {
		b, _ := r.BitString(64, 64, false)
		var v uint64
		for _, o := range b {
			v = v<<8 | uint64(o)
		}
		t.NTP = &v
	}
	seqEnd(r, ext, p[1])
	return t
}

// Point is one Level C point (PointItem): range 0.1 m, radial velocity
// 0.01 m/s (positive away), azimuth and zenith 0.1 degree, power 0.1 dB.
type Point struct {
	Range, RadialVelocity, Azimuth, Zenith, Power int
	Confidence                                    *int
	Uncertainty                                   *PointUncertainty
}

// PointUncertainty: standard deviations, range 0.01 m, radial velocity
// 0.001 m/s, angles 0.01 degree.
type PointUncertainty struct{ Range, RadialVelocity, Azimuth, Zenith int }

// PortPoints are the points of one antenna port.
type PortPoints struct {
	Port   int
	Points []Point
}

// TRPMeasurement is one TRP sensing measurement item.
type TRPMeasurement struct {
	TRPID int
	Time  TimeStamp
	Ports []PortPoints
}

// Object is one Level D sensing object item.
type Object struct {
	Time     *TimeStamp
	ID       int
	Detected bool
	Sets     []ObjectSet
}

// ObjectSet is a measurement set of a detected object: LPP encodings.
type ObjectSet struct {
	Position, Velocity []byte
	Time               TimeStamp
}

// Results is the Measurement Results IE (9.2.1.14).
type Results struct {
	Objects bool // objectResults, else pointResults
	TRPs    []TRPMeasurement
	List    []Object
}

func (m Results) write(w *aper.Writer) {
	if m.Objects {
		w.Constrained(1, 0, 2)
		seqStart(w, false)
		w.Length(len(m.List), 1, maxnoofObjects)
		for _, o := range m.List {
			seqStart(w, o.Time != nil, false)
			if o.Time != nil {
				o.Time.write(w)
			}
			w.ExtConstrained(int64(o.ID), 0, 65535)
			if !o.Detected {
				w.Constrained(0, 0, 2)
				w.Enumerated(0, 1, true)
				continue
			}
			w.Constrained(1, 0, 2)
			w.Length(len(o.Sets), 1, maxnoofObjectSets)
			for _, s := range o.Sets {
				seqStart(w, false)
				w.OctetString(s.Position, 0, -1)
				w.OctetString(s.Velocity, 0, -1)
				s.Time.write(w)
			}
		}
		return
	}
	w.Constrained(0, 0, 2)
	seqStart(w, false)
	w.Length(len(m.TRPs), 1, maxnoofTRPs)
	for _, t := range m.TRPs {
		seqStart(w, false)
		w.ExtConstrained(int64(t.TRPID), 1, 65535)
		t.Time.write(w)
		w.Length(len(t.Ports), 1, maxnoofAPs)
		for _, ap := range t.Ports {
			seqStart(w, false)
			w.ExtConstrained(int64(ap.Port), 0, 63)
			w.Length(len(ap.Points), 0, maxnoofPoints)
			for _, p := range ap.Points {
				p.write(w)
			}
		}
	}
}

func (p Point) write(w *aper.Writer) {
	seqStart(w, p.Confidence != nil, p.Uncertainty != nil, false)
	w.Constrained(int64(p.Range), 0, 65535)
	w.Constrained(int64(p.RadialVelocity), -20000, 20000)
	w.Constrained(int64(p.Azimuth), 0, 3599)
	w.Constrained(int64(p.Zenith), 0, 1800)
	w.Constrained(int64(p.Power), -1500, 1500)
	if p.Confidence != nil {
		w.Constrained(int64(*p.Confidence), 0, 100)
	}
	if u := p.Uncertainty; u != nil {
		seqStart(w, false)
		w.Constrained(int64(u.Range), 0, 10000)
		w.Constrained(int64(u.RadialVelocity), 0, 10000)
		w.Constrained(int64(u.Azimuth), 0, 3600)
		w.Constrained(int64(u.Zenith), 0, 3600)
	}
}

func readPoint(r *aper.Reader) Point {
	ext, p := seqRead(r, 3)
	pt := Point{
		Range: int(r.Constrained(0, 65535)), RadialVelocity: int(r.Constrained(-20000, 20000)),
		Azimuth: int(r.Constrained(0, 3599)), Zenith: int(r.Constrained(0, 1800)), Power: int(r.Constrained(-1500, 1500)),
	}
	if p[0] {
		c := int(r.Constrained(0, 100))
		pt.Confidence = &c
	}
	if p[1] {
		uext, up := seqRead(r, 1)
		pt.Uncertainty = &PointUncertainty{
			Range: int(r.Constrained(0, 10000)), RadialVelocity: int(r.Constrained(0, 10000)),
			Azimuth: int(r.Constrained(0, 3600)), Zenith: int(r.Constrained(0, 3600)),
		}
		seqEnd(r, uext, up[0])
	}
	seqEnd(r, ext, p[2])
	return pt
}

func readResults(r *aper.Reader) Results {
	var m Results
	switch r.Constrained(0, 2) {
	case 0:
		ext, p := seqRead(r, 1)
		n := r.Length(1, maxnoofTRPs)
		for i := 0; i < n && r.Err() == nil; i++ {
			text, tp := seqRead(r, 1)
			t := TRPMeasurement{TRPID: int(r.ExtConstrained(1, 65535)), Time: readTimeStamp(r)}
			na := r.Length(1, maxnoofAPs)
			for j := 0; j < na && r.Err() == nil; j++ {
				aext, ap := seqRead(r, 1)
				pp := PortPoints{Port: int(r.ExtConstrained(0, 63))}
				np := r.Length(0, maxnoofPoints)
				for k := 0; k < np && r.Err() == nil; k++ {
					pp.Points = append(pp.Points, readPoint(r))
				}
				seqEnd(r, aext, ap[0])
				t.Ports = append(t.Ports, pp)
			}
			seqEnd(r, text, tp[0])
			m.TRPs = append(m.TRPs, t)
		}
		seqEnd(r, ext, p[0])
	case 1:
		m.Objects = true
		ext, p := seqRead(r, 1)
		n := r.Length(1, maxnoofObjects)
		for i := 0; i < n && r.Err() == nil; i++ {
			oext, op := seqRead(r, 2)
			var o Object
			if op[0] {
				t := readTimeStamp(r)
				o.Time = &t
			}
			o.ID = int(r.ExtConstrained(0, 65535))
			switch r.Constrained(0, 2) {
			case 0:
				r.Enumerated(1, true)
			case 1:
				o.Detected = true
				ns := r.Length(1, maxnoofObjectSets)
				for k := 0; k < ns && r.Err() == nil; k++ {
					sext, sp := seqRead(r, 1)
					s := ObjectSet{Position: r.OctetString(0, -1), Velocity: r.OctetString(0, -1), Time: readTimeStamp(r)}
					seqEnd(r, sext, sp[0])
					o.Sets = append(o.Sets, s)
				}
			default:
				r.Fail(errChoiceExtension)
			}
			seqEnd(r, oext, op[1])
			m.List = append(m.List, o)
		}
		seqEnd(r, ext, p[0])
	default:
		r.Fail(errChoiceExtension)
	}
	return m
}
