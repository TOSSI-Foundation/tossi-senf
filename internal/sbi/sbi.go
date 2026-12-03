// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package sbi holds the HTTP/2 plumbing of the service based interface
// (TS 29.500): server, client, JSON bodies and problem details.
package sbi

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	stdlog "log"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/models"
)

// Media types, TS 29.500 clause 5.4.
const (
	ContentJSON        = "application/json"
	ContentProblemJSON = "application/problem+json"
	ContentPatchJSON   = "application/json-patch+json"
)

// MaxBodyBytes bounds a request or response body.
const MaxBodyBytes = 1 << 20

// Protocol error causes of TS 29.500 table 5.2.7.2-1 used by the SenF.
const (
	CauseInvalidAPI           = "INVALID_API"
	CauseInvalidMsgFormat     = "INVALID_MSG_FORMAT"
	CauseMandatoryIEMissing   = "MANDATORY_IE_MISSING"
	CauseMandatoryIEIncorrect = "MANDATORY_IE_INCORRECT"
	CauseOptionalIEIncorrect  = "OPTIONAL_IE_INCORRECT"
	CauseSubscriptionNotFound = "SUBSCRIPTION_NOT_FOUND"
	CauseSystemFailure        = "SYSTEM_FAILURE"
	CauseMaxJSONSizeExceeded  = "MAX_JSON_SIZE_EXCEEDED"
)

// NewServer returns an HTTP server speaking HTTP/2 (TS 29.500 5.2.1) with
// prior knowledge over cleartext TCP and through ALPN over TLS. HTTP/1.1
// stays enabled for tools such as curl without --http2.
func NewServer(addr string, h http.Handler, log *slog.Logger) *http.Server {
	p := new(http.Protocols)
	p.SetHTTP1(true)
	p.SetHTTP2(true)
	p.SetUnencryptedHTTP2(true)
	return &http.Server{
		Addr: addr, Handler: h, Protocols: p,
		ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
		ErrorLog: stdlog.New(serverErrors{log.With("part", "sbi")}, "", 0),
	}
}

// serverErrors writes the HTTP server's own error lines at WARN, except a TLS handshake that ends before it starts
// (EOF): that is a TCP health probe opening and closing the TLS port (Kubernetes' readiness and liveness probes),
// and it is DEBUG, as in the other TossiCore NFs.
type serverErrors struct{ log *slog.Logger }

func (w serverErrors) Write(p []byte) (int, error) {
	msg := strings.TrimSpace(string(p))
	if strings.Contains(msg, "TLS handshake error") && strings.HasSuffix(msg, ": EOF") {
		w.log.Debug(msg)
	} else {
		w.log.Warn(msg)
	}
	return len(p), nil
}

// ClientTLS returns a TLS 1.2+ client configuration; caFile, when set,
// replaces the system roots.
func ClientTLS(caFile string) (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if caFile == "" {
		return cfg, nil
	}
	pem, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("CA bundle: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("CA bundle %s: no PEM certificate", caFile)
	}
	cfg.RootCAs = pool
	return cfg, nil
}

// NewClient returns an HTTP/2 client: prior knowledge for http URIs, ALPN
// h2 for https. Redirects are not followed automatically (the notifier
// handles 307/308 as TS 29.500 6.10.9 describes).
func NewClient(t *tls.Config) *http.Client {
	p := new(http.Protocols)
	p.SetHTTP2(true)
	p.SetUnencryptedHTTP2(true)
	return &http.Client{
		Transport: &http.Transport{
			Protocols: p, TLSClientConfig: t,
			DialContext:         (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			MaxIdleConnsPerHost: 4, IdleConnTimeout: 90 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Problem is an error answer carried as ProblemDetails.
type Problem struct {
	Status int
	Body   any // models.ProblemDetails or an extension of it
}

// NewProblem builds a ProblemDetails answer.
func NewProblem(status int, cause, detail string, params ...models.InvalidParam) *Problem {
	return &Problem{Status: status, Body: models.ProblemDetails{
		Status: status, Cause: cause, Detail: detail, Title: http.StatusText(status), InvalidParams: params,
	}}
}

func (p *Problem) Error() string { return fmt.Sprintf("%d %+v", p.Status, p.Body) }

// WriteProblem writes p as application/problem+json.
func WriteProblem(w http.ResponseWriter, p *Problem) {
	raw, err := json.Marshal(p.Body)
	if err != nil {
		raw = []byte(`{"status":500,"cause":"SYSTEM_FAILURE"}`)
		p.Status = http.StatusInternalServerError
	}
	w.Header().Set("Content-Type", ContentProblemJSON)
	w.WriteHeader(p.Status)
	write(w, raw)
}

// write sends a body; a failed write means the peer went away and the
// request is over either way.
func write(w http.ResponseWriter, raw []byte) {
	if _, err := w.Write(raw); err != nil {
		return
	}
}

// WriteJSON writes a JSON body.
func WriteJSON(w http.ResponseWriter, status int, body any) {
	raw, err := json.Marshal(body)
	if err != nil {
		WriteProblem(w, NewProblem(http.StatusInternalServerError, CauseSystemFailure, "encode response"))
		return
	}
	w.Header().Set("Content-Type", ContentJSON)
	w.WriteHeader(status)
	write(w, raw)
}

// ReadJSON decodes a request body of the given media type into v. Unknown
// attributes are ignored, as TS 29.500 5.2.9 asks of receivers.
func ReadJSON(r *http.Request, media string, v any) *Problem {
	ct, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || ct != media {
		return &Problem{Status: http.StatusUnsupportedMediaType, Body: models.ProblemDetails{
			Status: http.StatusUnsupportedMediaType, Title: "Unsupported Media Type", Detail: "expected " + media,
		}}
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, MaxBodyBytes+1))
	if err != nil {
		return NewProblem(http.StatusBadRequest, CauseInvalidMsgFormat, err.Error())
	}
	if len(raw) > MaxBodyBytes {
		return NewProblem(http.StatusRequestEntityTooLarge, CauseMaxJSONSizeExceeded, "body too large")
	}
	if err := json.Unmarshal(raw, v); err != nil {
		var te *json.UnmarshalTypeError
		if errors.As(err, &te) {
			return NewProblem(http.StatusBadRequest, CauseInvalidMsgFormat, err.Error(),
				models.InvalidParam{Param: "/" + strings.ReplaceAll(te.Field, ".", "/"), Reason: "wrong type"})
		}
		return NewProblem(http.StatusBadRequest, CauseInvalidMsgFormat, err.Error())
	}
	return nil
}
