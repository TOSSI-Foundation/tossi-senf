// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nrf

import (
	"encoding/json"
	"testing"

	"github.com/TOSSI-Foundation/tossi-senf/internal/config"
)

// The service area reaches the NRF as TS 29.510 senfInfo.serviceArea, through the Tossi-libs model.
func TestServiceAreaInTheLibsProfile(t *testing.T) {
	c, err := config.Parse([]byte("nfInstanceId: 9b2b6a3e-5c1d-4f7e-8a2b-3c4d5e6f7a80\nsbi: {registerAddress: senf, port: 29545}\n" +
		"nrf: {register: true, uri: http://nrf:29510, heartbeatSeconds: 10, plmnList: [{mcc: '001', mnc: '01'}],\n" +
		"      serviceArea: [{shape: POINT_UNCERTAINTY_CIRCLE, point: {lat: 28.6129409, lon: 77.2290487}, uncertainty: 3000}]}\n" +
		"source: {type: sim, sim: {}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := BuildProfile(c)
	if err != nil {
		t.Fatal(err)
	}
	m, err := p.ToMap()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(m)
	var back struct {
		Fqdn     string `json:"fqdn"`
		SenfInfo struct {
			ServiceArea []map[string]any `json:"serviceArea"`
		} `json:"senfInfo"`
	}
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if back.Fqdn != "senf" || len(back.SenfInfo.ServiceArea) != 1 {
		t.Fatalf("profile %s", raw)
	}
	a := back.SenfInfo.ServiceArea[0]
	pt, _ := a["point"].(map[string]any)
	if a["shape"] != "POINT_UNCERTAINTY_CIRCLE" || pt["lat"] != 28.6129409 || a["uncertainty"] != float64(3000) {
		t.Fatalf("serviceArea %v", a)
	}
}
