// Copyright (c) 2025 Reliant Labs

// Package sender is webhooks out's one outbound boundary: it POSTs a signed
// delivery to a customer's endpoint through the SSRF guard http/request@1
// uses (internal/netguard), and reports the status code.
//
// The guard vets the address actually dialed (no loopback, private,
// link-local, metadata or transition address, so DNS rebinding cannot reach
// one); no ambient proxy is used; and redirects are never followed, so a 3xx
// is the answer (a redirect is how a public URL would reach a private one).
package sender

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/reliant/internal/netguard"
)

// RequestTimeout bounds one request, connect to last byte.
const RequestTimeout = 15 * time.Second

// maxResponseBytes is how much of a response is read (and discarded) so the
// connection can be reused.
const maxResponseBytes = 64 << 10

// UserAgent identifies the sender to a receiver.
const UserAgent = "Reliant-Webhooks/1"

// Dialer connects to a vetted address. *netguard.Guard is one.
type Dialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// Deps holds the sender's collaborators.
type Deps struct {
	// Guard dials; nil is netguard.New(), the guard http/request@1 uses.
	//
	// forge:optional-dep
	Guard Dialer
}

//forge:contract
type service struct {
	client *http.Client
}

// New builds the sender.
//
// forge:constructor
func New(deps Deps) (Service, error) {
	var guard Dialer = netguard.New()
	if deps.Guard != nil {
		guard = deps.Guard
	}
	return &service{client: &http.Client{
		// netguard.Guard.Transport's shape over the dialer: no ambient proxy
		// (a proxy would dial on our behalf, unguarded). Traced like every
		// outbound call (a client span per attempt).
		Transport: observe.NewHTTPTransport(&http.Transport{
			DialContext:           guard.DialContext,
			Proxy:                 nil,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: RequestTimeout,
			MaxIdleConns:          32,
			IdleConnTimeout:       30 * time.Second,
		}),
		Timeout: RequestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}, nil
}

// Post sends body to url as application/json with header added, and returns
// the response's status code. An error means no response came: the guard
// refused the destination, the connection failed, or it timed out.
func (s *service) Post(ctx context.Context, url string, header http.Header, body []byte) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("build request: %w", err)
	}
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", UserAgent)
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
	return resp.StatusCode, nil
}
