// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nsap

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/TOSSI-Foundation/tossi-senf/internal/testvec"
)

func newMessage(kind string) Message {
	switch kind {
	case "NsSetupRequest":
		return &NsSetupRequest{}
	case "NsSetupResponse":
		return &NsSetupResponse{}
	case "NsSetupFailure":
		return &NsSetupFailure{}
	case "RANConfigurationUpdate":
		return &RANConfigurationUpdate{}
	case "RANConfigurationUpdateAcknowledge":
		return &RANConfigurationUpdateAcknowledge{}
	case "RANConfigurationUpdateFailure":
		return &RANConfigurationUpdateFailure{}
	case "SensingRequest":
		return &SensingRequest{}
	case "SensingResponse":
		return &SensingResponse{}
	case "SensingFailure":
		return &SensingFailure{}
	case "SensingModificationRequest":
		return &SensingModificationRequest{}
	case "SensingModificationResponse":
		return &SensingModificationResponse{}
	case "SensingModificationFailure":
		return &SensingModificationFailure{}
	case "SensingAbort":
		return &SensingAbort{}
	case "SensingFailureIndication":
		return &SensingFailureIndication{}
	case "SensingReport":
		return &SensingReport{}
	case "ErrorIndication":
		return &ErrorIndication{}
	}
	return nil
}

// deref turns *T into T (the messages implement Message on values).
func deref(m Message) Message { return reflect.ValueOf(m).Elem().Interface().(Message) }

// Every message type against pycrate compiled from nsap-draft.asn: the Go
// encoding must equal pycrate's byte for byte, and decoding pycrate's
// bytes must give a message that encodes to the same bytes.
func TestAgainstPycrate(t *testing.T) {
	var cases []struct {
		Kind string          `json:"kind"`
		Go   json.RawMessage `json:"go"`
		Hex  string          `json:"hex"`
	}
	testvec.Load(t, "nsap", &cases)
	if len(cases) == 0 {
		t.Fatal("no vectors")
	}
	kinds := map[string]int{}
	for i, c := range cases {
		m := newMessage(c.Kind)
		if m == nil {
			t.Fatalf("%d: unknown kind %s", i, c.Kind)
		}
		if err := json.Unmarshal(c.Go, m); err != nil {
			t.Fatalf("%d %s: %v", i, c.Kind, err)
		}
		got, err := Encode(deref(m))
		if err != nil {
			t.Fatalf("%d %s: encode: %v", i, c.Kind, err)
		}
		if h := hex.EncodeToString(got); h != c.Hex {
			t.Fatalf("%d %s:\n go      %s\n pycrate %s\n value %s", i, c.Kind, h, c.Hex, c.Go)
		}
		raw, err := hex.DecodeString(c.Hex)
		if err != nil {
			t.Fatal(err)
		}
		parsed, _, err := Parse(raw)
		if err != nil {
			t.Fatalf("%d %s: parse: %v", i, c.Kind, err)
		}
		if reflect.TypeOf(parsed) != reflect.TypeOf(deref(m)) {
			t.Fatalf("%d: parsed as %T", i, parsed)
		}
		again, err := Encode(parsed)
		if err != nil || hex.EncodeToString(again) != c.Hex {
			t.Fatalf("%d %s: decode then encode differs: %v\n %x\n %s", i, c.Kind, err, again, c.Hex)
		}
		kinds[c.Kind]++
	}
	if len(kinds) != 16 {
		t.Fatalf("only %d message types covered", len(kinds))
	}
	t.Logf("%d PDUs of %d message types agree with pycrate", len(cases), len(kinds))
}

// A missing mandatory IE and an unknown IE with criticality reject are
// reported; an unknown IE with criticality ignore is skipped.
func TestCriticality(t *testing.T) {
	p, err := SensingAbort{MeasurementID: 9}.PDU()
	if err != nil {
		t.Fatal(err)
	}
	enc := func(q PDU) []byte {
		b, err := q.Encode()
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	withIgnore := *p
	withIgnore.IEs = append(append([]IE(nil), p.IEs...), IE{ID: 999, Criticality: Ignore, Value: []byte{0}})
	raw := enc(withIgnore)
	if m, _, err := Parse(raw); err != nil || m.(SensingAbort).MeasurementID != 9 {
		t.Fatalf("unknown ignore IE: %v %v", m, err)
	}
	withReject := *p
	withReject.IEs = append(append([]IE(nil), p.IEs...), IE{ID: 999, Criticality: Reject, Value: []byte{0}})
	raw = enc(withReject)
	var ie *IEError
	if _, _, err := Parse(raw); !errors.As(err, &ie) || ie.ID != 999 {
		t.Fatalf("unknown reject IE: %v", err)
	}
	missing := *p
	missing.IEs = nil
	raw = enc(missing)
	if _, _, err := Parse(raw); !errors.As(err, &ie) || !ie.Missing || ie.ID != IDMeasurementID {
		t.Fatalf("missing mandatory IE: %v", err)
	}
	if _, err := Encode(ErrorIndication{}); err == nil {
		t.Fatal("empty error indication accepted")
	}
}

func FuzzParse(f *testing.F) {
	for _, m := range []Message{SensingAbort{MeasurementID: 1}, NsSetupResponse{SenFName: Name{Printable: "senf"}}} {
		b, err := Encode(m)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		m, _, err := Parse(b)
		if err != nil || m == nil {
			return
		}
		// whatever decodes cleanly must encode again
		if _, err := Encode(m); err != nil {
			t.Fatalf("decoded %T does not encode: %v", m, err)
		}
	})
}
