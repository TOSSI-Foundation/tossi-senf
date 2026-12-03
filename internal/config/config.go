// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package config reads the SenF configuration. The YAML file is turned into
// JSON before decoding, so areas and other 3GPP data types are written with
// the attribute names of their OpenAPI definitions (e.g. TS 29.572
// GeographicArea: shape, pointList, point, uncertainty).
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"strconv"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/auth"
	"github.com/TOSSI-Foundation/tossi-senf/internal/fusion"
	"github.com/TOSSI-Foundation/tossi-senf/internal/models"
	"github.com/TOSSI-Foundation/tossi-senf/internal/track"
	"go.yaml.in/yaml/v4"
)

// Config is the whole configuration.
type Config struct {
	NfInstanceID  string         `json:"nfInstanceId"`
	Sbi           Sbi            `json:"sbi"`
	Nrf           Nrf            `json:"nrf"`
	Sensing       Sensing        `json:"sensing"`
	Authorization Authorization  `json:"authorization"`
	Source        Source         `json:"source"`
	Processing    *fusion.Params `json:"processing,omitempty"`
	Tracking      *Tracking      `json:"tracking,omitempty"`
	Logging       Logging        `json:"logging"`
}

// Logging selects the log level, as in every TossiCore NF.
type Logging struct {
	Level string `json:"level"` // debug, info, warn, error
}

// Sbi is the service based interface of the SenF.
type Sbi struct {
	Scheme          string `json:"scheme"`      // http or https
	BindAddress     string `json:"bindAddress"` // listen address
	Port            int    `json:"port"`
	RegisterAddress string `json:"registerAddress"` // IP or FQDN given to the NRF and in Location headers
	TLSCert         string `json:"tlsCert,omitempty"`
	TLSKey          string `json:"tlsKey,omitempty"`
	CABundle        string `json:"caBundle,omitempty"` // for https clients (NRF, notification targets)
}

// Mcc and Mnc patterns of TS 29.571 table 5.4.2-1.
var (
	mccRe = regexp.MustCompile(`^\d{3}$`)
	mncRe = regexp.MustCompile(`^\d{2,3}$`)
)

// Nrf is the NRF registration (TS 29.510).
type Nrf struct {
	URI              string `json:"uri"`
	Register         bool   `json:"register"`
	HeartbeatSeconds int    `json:"heartbeatSeconds"`
	// ServiceArea is put in senfInfo.serviceArea (type FFS in TS 29.510
	// v20.1.0: a GeographicArea list here). Empty: any area.
	ServiceArea []models.GeographicArea `json:"serviceArea,omitempty"`
	// PlmnList is NFProfile.plmnList. Empty: the NRF fills in its own.
	PlmnList []models.PlmnID `json:"plmnList,omitempty"`
}

// Sensing holds the service settings.
type Sensing struct {
	ConfidencePercent     int `json:"confidencePercent"`     // of reported shapes
	MeasurementIntervalMs int `json:"measurementIntervalMs"` // asked of the gNBs
	OneTimeRounds         int `json:"oneTimeRounds"`
}

// Authorization is the AF authorization data (TS 23.137 table 5.1.2-1).
type Authorization struct {
	SuggestOnReject bool    `json:"suggestOnReject"`
	GeoidUndulation float64 `json:"geoidUndulation"` // m, see area.New
	AFs             []AF    `json:"afs"`
}

// AF is one entry of the authorization data.
type AF struct {
	AfID           string                     `json:"afId"`
	SensingTypes   []models.SensingType       `json:"sensingTypes"`
	AllowedAreas   []models.TargetSensingArea `json:"allowedAreas,omitempty"`
	ForbiddenAreas []models.TargetSensingArea `json:"forbiddenAreas,omitempty"`
	Period         *models.TimeWindow         `json:"period,omitempty"`
}

// Source selects where measurements come from.
type Source struct {
	Type string `json:"type"` // "ns" (gNBs over the Ns interface) or "sim"
	Sim  *Sim   `json:"sim,omitempty"`
	Ns   *Ns    `json:"ns,omitempty"`
}

// Ns is the Ns interface endpoint (TS 38.482): the SenF listens, the gNBs
// open the SCTP associations. Port and ppid are not assigned yet.
type Ns struct {
	BindAddress string `json:"bindAddress"`
	Port        int    `json:"port"`
	PPID        uint32 `json:"ppid"`
	SenFName    string `json:"senfName"`
}

// Sim is the simulated scenario (TR 38.765 Annex A UMa-AV).
type Sim struct {
	Lat              float64 `json:"lat"`
	Lon              float64 `json:"lon"`
	ISD              float64 `json:"isd"`
	TargetsPerSector int     `json:"targetsPerSector"`
	Seed             uint64  `json:"seed"`
	Calibration      string  `json:"calibration"` // nist52 (default) or nist37
}

// Tracking overrides tracker settings.
type Tracking struct {
	Q             *float64 `json:"q,omitempty"`
	QVertical     *float64 `json:"qVertical,omitempty"`
	ConfirmM      *int     `json:"confirmM,omitempty"`
	ConfirmN      *int     `json:"confirmN,omitempty"`
	InitExclusion *float64 `json:"initExclusion,omitempty"`
}

// Load reads and checks a configuration file.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(raw)
}

// Parse decodes YAML (or JSON) configuration text.
func Parse(raw []byte) (*Config, error) {
	var y any
	if err := yaml.Unmarshal(raw, &y); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	j, err := json.Marshal(y)
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	c := &Config{
		Sbi:     Sbi{Scheme: "http", BindAddress: "0.0.0.0", Port: 8000},
		Nrf:     Nrf{HeartbeatSeconds: 10},
		Sensing: Sensing{ConfidencePercent: 68, MeasurementIntervalMs: 1024, OneTimeRounds: 5},
		Source:  Source{Type: "sim"},
		Logging: Logging{Level: "info"},
		// pre-filled so a partial block only changes what it names
		Processing: func() *fusion.Params { p := fusion.DefaultParams; return &p }(),
	}
	if err := json.Unmarshal(j, c); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return c, c.check()
}

func (c *Config) check() error {
	var errs []error
	if c.NfInstanceID == "" {
		errs = append(errs, errors.New("nfInstanceId missing"))
	}
	if c.Sbi.Scheme != "http" && c.Sbi.Scheme != "https" {
		errs = append(errs, fmt.Errorf("sbi.scheme %q", c.Sbi.Scheme))
	}
	if c.Sbi.Scheme == "https" && (c.Sbi.TLSCert == "" || c.Sbi.TLSKey == "") {
		errs = append(errs, errors.New("https needs sbi.tlsCert and sbi.tlsKey"))
	}
	if c.Sbi.RegisterAddress == "" {
		errs = append(errs, errors.New("sbi.registerAddress missing"))
	}
	for _, p := range c.Nrf.PlmnList {
		if !mccRe.MatchString(p.Mcc) || !mncRe.MatchString(p.Mnc) {
			errs = append(errs, fmt.Errorf("nrf.plmnList: bad PLMN %s-%s", p.Mcc, p.Mnc))
		}
	}
	if c.Nrf.Register && c.Nrf.URI == "" {
		errs = append(errs, errors.New("nrf.uri missing"))
	}
	if p := c.Sensing.ConfidencePercent; p < 1 || p > 99 {
		errs = append(errs, fmt.Errorf("sensing.confidencePercent %d", p))
	}
	switch c.Source.Type {
	case "sim":
		if c.Source.Sim == nil {
			errs = append(errs, errors.New("source.sim missing"))
		}
	case "ns":
		if c.Source.Ns == nil || c.Source.Ns.Port == 0 {
			errs = append(errs, errors.New("source.ns.port missing"))
		} else if c.Source.Ns.BindAddress == "" {
			c.Source.Ns.BindAddress = "0.0.0.0"
		}
	default:
		errs = append(errs, fmt.Errorf("source.type %q (ns or sim)", c.Source.Type))
	}
	return errors.Join(errs...)
}

// APIRoot is {apiRoot} of this SenF.
func (c *Config) APIRoot() string {
	return c.Sbi.Scheme + "://" + net.JoinHostPort(c.Sbi.RegisterAddress, strconv.Itoa(c.Sbi.Port))
}

// MeasurementInterval returns the sensing report period asked of the gNBs.
func (c *Config) MeasurementInterval() time.Duration {
	return time.Duration(c.Sensing.MeasurementIntervalMs) * time.Millisecond
}

// AuthTable returns the authorization data.
func (c *Config) AuthTable() auth.Table {
	t := auth.Table{Suggest: c.Authorization.SuggestOnReject, Undulation: c.Authorization.GeoidUndulation}
	for _, a := range c.Authorization.AFs {
		t.AFs = append(t.AFs, auth.AF{
			AfID: a.AfID, SensingTypes: a.SensingTypes, Allowed: a.AllowedAreas,
			Forbidden: a.ForbiddenAreas, Period: a.Period,
		})
	}
	return t
}

// TrackConfig returns the tracker settings with the overrides applied.
func (c *Config) TrackConfig() track.Config {
	t := track.DefaultConfig
	if o := c.Tracking; o != nil {
		if o.Q != nil {
			t.Motion.Q = *o.Q
		}
		if o.QVertical != nil {
			t.Motion.QVertical = *o.QVertical
		}
		if o.ConfirmM != nil {
			t.ConfirmM = *o.ConfirmM
		}
		if o.ConfirmN != nil {
			t.ConfirmN = *o.ConfirmN
		}
		if o.InitExclusion != nil {
			t.InitExclusion = *o.InitExclusion
		}
	}
	return t
}
