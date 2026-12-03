// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package monosense

import "testing"

// PLMN Identity octets (TS 38.413 9.3.3.5, as TS 24.501 9.11.3.4).
func TestPLMNBCD(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want [3]byte
	}{
		{"00101", [3]byte{0x00, 0xf1, 0x10}},  // MCC 001, MNC 01
		{"310260", [3]byte{0x13, 0x00, 0x62}}, // MCC 310, MNC 260
		{"26201", [3]byte{0x62, 0xf2, 0x10}},  // MCC 262, MNC 01
	} {
		got, err := PLMNBCD(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("%s: % x, %v; want % x", tc.in, got, err, tc.want)
		}
	}
	for _, bad := range []string{"", "0010", "0010a", "1234567"} {
		if _, err := PLMNBCD(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

// SFN and slot of radio time: 30 kHz at 23.04 Msps, 230400 samples per
// frame, 11520 per slot, SFN 0 at radio time sfn0.
func TestSFNSlot(t *testing.T) {
	const fs, sfn0 = 23.04e6, 1000
	for _, tc := range []struct {
		ts        uint64
		sfn, slot int
		mu        int
		note      string
	}{
		{1000, 0, 0, 1, "SFN 0 starts"},
		{1000 + 11520*3 + 5, 0, 3, 1, "inside slot 3"},
		{1000 + 230400*7 + 11520*19, 7, 19, 1, "last slot of frame 7"},
		{1000 + 230400*1024, 0, 0, 1, "SFN wraps at 1024"},
		{999, 1023, 19, 1, "just before SFN 0"},
		{1000 + 230400*2 + 23040*4, 2, 4, 0, "15 kHz: slot 4"},
	} {
		sfn, slot := sfnSlot(tc.ts, sfn0, fs, tc.mu)
		if sfn != tc.sfn || slot != tc.slot {
			t.Fatalf("%s: SFN %d slot %d, want %d %d", tc.note, sfn, slot, tc.sfn, tc.slot)
		}
	}
}
