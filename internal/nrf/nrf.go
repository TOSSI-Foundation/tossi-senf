// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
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

	"github.com/TOSSI-Foundation/tossi-senf/internal/config"
	"github.com/TOSSI-Foundation/tossi-senf/internal/models"
	"github.com/TOSSI-Foundation/tossi-senf/internal/sbi"

	tm "github.com/TOSSI-Foundation/Tossi-libs/openapi/models"
)

// API versions served (TS 29.545 v0.3.0 annex A.2).
const (
	APIVersion        = "v1"
	APIFullVersion    = "1.0.0-alpha.1"
	ServiceInstanceID = "nsenf-sensing-1"
	statusRegistered  = string(tm.NFSTATUS_REGISTERED)
)

// BuildProfile returns the SenF's NF profile, in Tossi-libs' TS 29.510 models (as every TossiCore NF builds its own):
// NF type SENF, the nsenf-sensing service and senfInfo.
func BuildProfile(c *config.Config) (tm.NFProfile, error) {
	svc := tm.NFService{
		ServiceInstanceId: ServiceInstanceID, ServiceName: tm.SERVICENAME_NSENF_SENSING,
		Versions: []tm.NFServiceVersion{{ApiVersionInUri: APIVersion, ApiFullVersion: APIFullVersion}},
		Scheme:   tm.UriScheme(c.Sbi.Scheme), NfServiceStatus: tm.NFSERVICESTATUS_REGISTERED,
		AllowedNfTypes: []tm.NFType{tm.NFTYPE_NEF, tm.NFTYPE_AF},
	}
	name := "tossi-senf"
	hb := int32(c.Nrf.HeartbeatSeconds)
	p := tm.NFProfile{
		NfInstanceId: c.NfInstanceID, NfInstanceName: &name, NfType: tm.NFTYPE_SENF, NfStatus: tm.NFSTATUS_REGISTERED,
		HeartBeatTimer: &hb,
	}
	for _, pl := range c.Nrf.PlmnList {
		p.PlmnList = append(p.PlmnList, tm.PlmnId{Mcc: pl.Mcc, Mnc: pl.Mnc})
	}
	// the service area: the SenF's own GAD shapes (TS 23.032) in the libs' GeographicArea, through their common JSON form
	info := tm.SenfInfo{}
	if len(c.Nrf.ServiceArea) > 0 {
		raw, err := json.Marshal(c.Nrf.ServiceArea)
		if err != nil {
			return p, err
		}
		if err := json.Unmarshal(raw, &info.ServiceArea); err != nil {
			return p, fmt.Errorf("senfInfo.serviceArea: %w", err)
		}
	}
	p.SenfInfo = &info
	port := int32(c.Sbi.Port)
	tcp := tm.TRANSPORTPROTOCOL_TCP
	ep := tm.IpEndPoint{Transport: &tcp, Port: &port}
	if ip := net.ParseIP(c.Sbi.RegisterAddress); ip != nil && ip.To4() != nil {
		a := ip.String()
		p.Ipv4Addresses, ep.Ipv4Address = []string{a}, &a
	} else if ip != nil {
		a := ip.String()
		p.Ipv6Addresses, ep.Ipv6Address = []string{a}, &a
	} else {
		f := c.Sbi.RegisterAddress
		p.Fqdn, svc.Fqdn = &f, &f
	}
	svc.IpEndPoints = []tm.IpEndPoint{ep}
	p.NfServices = []tm.NFService{svc}
	p.SetNfServiceList(map[string]tm.NFService{ServiceInstanceID: svc})
	return p, nil
}

// Client keeps the registration alive.
type Client struct {
	cfg     *config.Config
	http    *http.Client
	log     *slog.Logger
	profile tm.NFProfile
	// Registered, when set, is called after each successful registration (the first one makes the SenF ready).
	Registered func(heartbeat time.Duration)
}

// New returns an NRF client.
func New(c *config.Config, h *http.Client, log *slog.Logger) (*Client, error) {
	p, err := BuildProfile(c)
	if err != nil {
		return nil, err
	}
	return &Client{cfg: c, http: h, log: log.With("part", "nrf"), profile: p}, nil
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
	// the libs model carries no JSON tags: ToMap gives its TS 29.510 JSON form, as the libs' own NRF client sends it
	body, err := c.profile.ToMap()
	if err != nil {
		return 0, err
	}
	st, raw, err := c.do(ctx, http.MethodPut, sbi.ContentJSON, body)
	if err != nil {
		return 0, err
	}
	if st != http.StatusOK && st != http.StatusCreated {
		return 0, fmt.Errorf("NFRegister: %d %s", st, raw)
	}
	var granted struct {
		HeartBeatTimer int `json:"heartBeatTimer"`
	}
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
