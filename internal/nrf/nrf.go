// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package nrf registers the SenF in the NRF (Nnrf_NFManagement, TS 29.510
// 5.2.2): NFRegister, NFUpdate heartbeat and NFDeregister. The profile
// carries NF type SENF, the nsenf-sensing service and senfInfo
// (TS 29.510 v20.1.0 6.1.6.2.143).
package nrf

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/Shiva-Marshall/tossi-senf/internal/config"
	"github.com/Shiva-Marshall/tossi-senf/internal/models"
	"github.com/Shiva-Marshall/tossi-senf/internal/sbi"
)

// API versions served (TS 29.545 v0.3.0 annex A.2).
const (
	APIVersion        = "v1"
	APIFullVersion    = "1.0.0-alpha.1"
	ServiceInstanceID = "nsenf-sensing-1"
	NFTypeSenF        = "SENF"
	ServiceName       = "nsenf-sensing"
	statusRegistered  = "REGISTERED"
)

type ipEndPoint struct {
	Ipv4Address string `json:"ipv4Address,omitempty"`
	Ipv6Address string `json:"ipv6Address,omitempty"`
	Transport   string `json:"transport"`
	Port        int    `json:"port"`
}

type nfService struct {
	ServiceInstanceID string       `json:"serviceInstanceId"`
	ServiceName       string       `json:"serviceName"`
	Versions          []version    `json:"versions"`
	Scheme            string       `json:"scheme"`
	NfServiceStatus   string       `json:"nfServiceStatus"`
	Fqdn              string       `json:"fqdn,omitempty"`
	IPEndPoints       []ipEndPoint `json:"ipEndPoints,omitempty"`
	AllowedNfTypes    []string     `json:"allowedNfTypes,omitempty"`
}

type version struct {
	APIVersionInURI string `json:"apiVersionInUri"`
	APIFullVersion  string `json:"apiFullVersion"`
}

// SenfInfo is TS 29.510 SenfInfo; serviceArea's type is FFS in v20.1.0 and
// is a GeographicArea list here.
type SenfInfo struct {
	ServiceArea []models.GeographicArea `json:"serviceArea,omitempty"`
}

// Profile is the subset of NFProfile (TS 29.510 6.1.6.2.2) the SenF sends.
type Profile struct {
	NfInstanceID   string               `json:"nfInstanceId"`
	NfInstanceName string               `json:"nfInstanceName,omitempty"`
	NfType         string               `json:"nfType"`
	NfStatus       string               `json:"nfStatus"`
	PlmnList       []models.PlmnID      `json:"plmnList,omitempty"`
	HeartBeatTimer int                  `json:"heartBeatTimer,omitempty"`
	Fqdn           string               `json:"fqdn,omitempty"`
	Ipv4Addresses  []string             `json:"ipv4Addresses,omitempty"`
	Ipv6Addresses  []string             `json:"ipv6Addresses,omitempty"`
	NfServices     []nfService          `json:"nfServices"`
	NfServiceList  map[string]nfService `json:"nfServiceList"`
	SenfInfo       *SenfInfo            `json:"senfInfo,omitempty"`
}

// BuildProfile returns the SenF's NF profile.
func BuildProfile(c *config.Config) Profile {
	svc := nfService{
		ServiceInstanceID: ServiceInstanceID, ServiceName: ServiceName,
		Versions: []version{{APIVersionInURI: APIVersion, APIFullVersion: APIFullVersion}},
		Scheme:   c.Sbi.Scheme, NfServiceStatus: statusRegistered,
		AllowedNfTypes: []string{"NEF", "AF"},
	}
	p := Profile{
		NfInstanceID: c.NfInstanceID, NfInstanceName: "tossi-senf", NfType: NFTypeSenF, NfStatus: statusRegistered,
		HeartBeatTimer: c.Nrf.HeartbeatSeconds, SenfInfo: &SenfInfo{ServiceArea: c.Nrf.ServiceArea},
		PlmnList: c.Nrf.PlmnList,
	}
	ep := ipEndPoint{Transport: "TCP", Port: c.Sbi.Port}
	if ip := net.ParseIP(c.Sbi.RegisterAddress); ip != nil && ip.To4() != nil {
		p.Ipv4Addresses, ep.Ipv4Address = []string{ip.String()}, ip.String()
		svc.IPEndPoints = []ipEndPoint{ep}
	} else if ip != nil {
		p.Ipv6Addresses, ep.Ipv6Address = []string{ip.String()}, ip.String()
		svc.IPEndPoints = []ipEndPoint{ep}
	} else {
		p.Fqdn, svc.Fqdn = c.Sbi.RegisterAddress, c.Sbi.RegisterAddress
		svc.IPEndPoints = []ipEndPoint{{Transport: "TCP", Port: c.Sbi.Port}}
	}
	p.NfServices = []nfService{svc}
	p.NfServiceList = map[string]nfService{ServiceInstanceID: svc}
	return p
}

// Client keeps the registration alive.
type Client struct {
	cfg     *config.Config
	http    *http.Client
	log     *slog.Logger
	profile Profile
	// Registered, when set, is called after each successful registration (the first one makes the SenF ready).
	Registered func(heartbeat time.Duration)
}

// New returns an NRF client.
func New(c *config.Config, h *http.Client, log *slog.Logger) *Client {
	return &Client{cfg: c, http: h, log: log.With("part", "nrf"), profile: BuildProfile(c)}
}

func (c *Client) url() string {
	return c.cfg.Nrf.URI + "/nnrf-nfm/v1/nf-instances/" + c.cfg.NfInstanceID
}

func (c *Client) do(ctx context.Context, method, ctype string, body any) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.url(), rd)
	if err != nil {
		return 0, nil, err
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, sbi.MaxBodyBytes))
	return resp.StatusCode, raw, err
}

// Register sends NFRegister (PUT, TS 29.510 5.2.2.2.2) and returns the
// heartbeat period the NRF granted.
func (c *Client) Register(ctx context.Context) (time.Duration, error) {
	st, raw, err := c.do(ctx, http.MethodPut, sbi.ContentJSON, c.profile)
	if err != nil {
		return 0, err
	}
	if st != http.StatusOK && st != http.StatusCreated {
		return 0, fmt.Errorf("NFRegister: %d %s", st, raw)
	}
	var granted Profile
	hb := time.Duration(c.cfg.Nrf.HeartbeatSeconds) * time.Second
	if json.Unmarshal(raw, &granted) == nil && granted.HeartBeatTimer > 0 {
		hb = time.Duration(granted.HeartBeatTimer) * time.Second
	}
	return hb, nil
}

// Heartbeat sends NFUpdate with nfStatus REGISTERED (PATCH, 5.2.2.3.2);
// 404 means the NRF lost the profile and a new NFRegister is needed.
func (c *Client) Heartbeat(ctx context.Context) (lost bool, err error) {
	st, raw, err := c.do(ctx, http.MethodPatch, sbi.ContentPatchJSON,
		[]models.PatchItem{{Op: "replace", Path: "/nfStatus", Value: statusRegistered}})
	if err != nil {
		return false, err
	}
	switch st {
	case http.StatusOK, http.StatusNoContent:
		return false, nil
	case http.StatusNotFound:
		return true, nil
	default:
		return false, fmt.Errorf("NFUpdate: %d %s", st, raw)
	}
}

// Deregister sends NFDeregister (DELETE, 5.2.2.4.2).
func (c *Client) Deregister(ctx context.Context) error {
	st, raw, err := c.do(ctx, http.MethodDelete, "", nil)
	if err != nil {
		return err
	}
	if st != http.StatusNoContent && st != http.StatusOK && st != http.StatusNotFound {
		return fmt.Errorf("NFDeregister: %d %s", st, raw)
	}
	return nil
}

// Run registers and keeps the heartbeat until ctx ends, then deregisters.
// Registration is retried every 5 s while the NRF is unreachable.
func (c *Client) Run(ctx context.Context) {
	hb := time.Duration(0)
	for hb == 0 {
		var err error
		if hb, err = c.Register(ctx); err != nil {
			c.log.Warn("NRF registration failed, retrying", "err", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
		}
	}
	c.log.Info("Registered in the NRF", "nf_instance", c.cfg.NfInstanceID, "heartbeat_s", int(hb.Seconds()))
	if c.Registered != nil {
		c.Registered(hb)
	}
	t := time.NewTicker(hb)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			dctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			if err := c.Deregister(dctx); err != nil {
				c.log.Warn("NRF deregistration failed", "err", err)
			}
			cancel()
			return
		case <-t.C:
			lost, err := c.Heartbeat(ctx)
			switch {
			case err != nil:
				c.log.Warn("NRF heartbeat failed", "err", err)
			case lost:
				c.log.Warn("NRF lost the profile, registering again")
				if _, err := c.Register(ctx); err != nil {
					c.log.Warn("NRF registration failed", "err", err)
				}
			}
		}
	}
}
