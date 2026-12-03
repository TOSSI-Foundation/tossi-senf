// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"
)

func TestMetricsTextHasTheStatusNumbers(t *testing.T) {
	s := metricsText([]any{"subscriptions", 2, "gnbs", 1, "measurements", 37})
	for _, want := range []string{"senf_up 1", "senf_subscriptions 2", "senf_gnbs 1", "senf_measurements 37"} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q in\n%s", want, s)
		}
	}
}
