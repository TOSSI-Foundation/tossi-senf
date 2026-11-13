// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Shiva-Marshall/tossi-senf/internal/fusion"
	"github.com/Shiva-Marshall/tossi-senf/internal/models"
)

func TestSampleConfig(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	c, err := Load(filepath.Join(filepath.Dir(file), "..", "..", "config", "senfcfg.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if c.APIRoot() != "http://senf:8000" || c.Source.Sim.Lon != 11.6 || *c.Processing != fusion.DefaultParams {
		t.Fatalf("%+v", c)
	}
	a := c.AuthTable().AFs[0]
	if a.AfID != "utm-1" || a.Allowed[0].TargetArea.Shape != models.ShapePointUncertaintyCircle || *a.Allowed[0].TargetArea.Uncertainty != 3000 {
		t.Fatalf("authorization %+v", a)
	}
}

func TestPartialOverridesAndErrors(t *testing.T) {
	c, err := Parse([]byte("nfInstanceId: x\nsbi: {registerAddress: 10.0.0.1}\nsource: {type: sim, sim: {lat: 1, lon: 2}}\nprocessing: {Gate: 30}\ntracking: {confirmM: 2}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Processing.Gate != 30 || c.Processing.Votes != fusion.DefaultParams.Votes || c.TrackConfig().ConfirmM != 2 || c.TrackConfig().ConfirmN != 4 {
		t.Fatalf("overrides %+v %+v", c.Processing, c.TrackConfig())
	}
	for _, bad := range []string{
		"sbi: {registerAddress: a}\nsource: {type: sim, sim: {}}\n", // no id
		"nfInstanceId: x\nsbi: {registerAddress: a, scheme: https}\nsource: {type: sim, sim: {}}\n",
		"nfInstanceId: x\nsbi: {registerAddress: a}\nsource: {type: ns}\n", // no port
		"nfInstanceId: x\nsbi: {registerAddress: a}\nsource: {type: radar}\n",
		"nfInstanceId: x\nsbi: {registerAddress: a}\nsource: {type: sim, sim: {}}\nsensing: {confidencePercent: 100}\n",
		"nfInstanceId: x\nsbi: {registerAddress: a}\nsource: {type: sim, sim: {}}\nnrf: {plmnList: [{mcc: '01', mnc: '01'}]}\n",
		"nfInstanceId: x\nsbi: {registerAddress: a}\nsource: {type: sim, sim: {}}\nnrf: {plmnList: [{mcc: '001', mnc: '1a'}]}\n",
	} {
		if _, perr := Parse([]byte(bad)); perr == nil {
			t.Fatalf("accepted: %q", bad)
		}
	}
	c, err = Parse([]byte("nfInstanceId: x\nsbi: {registerAddress: a}\nsource: {type: sim, sim: {}}\nnrf: {plmnList: [{mcc: '001', mnc: '01'}]}\n"))
	if err != nil || len(c.Nrf.PlmnList) != 1 || c.Nrf.PlmnList[0].Mnc != "01" {
		t.Fatalf("plmnList %v %+v", err, c.Nrf.PlmnList)
	}
	if _, err := Load(filepath.Join(os.TempDir(), "does-not-exist.yaml")); err == nil {
		t.Fatal("missing file")
	}
}
