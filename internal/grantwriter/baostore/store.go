package baostore

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// The store client. Bodies here are trust config and policy text, never a
// secret value; an error names the method, path and status, never a body.

const (
	storeTimeout = 10 * time.Second
	// storeAttempts bounds repeats of an idempotent call answered with a 5xx:
	// a store on serializable storage can fail one of two concurrent writes.
	storeAttempts = 3
	storeBackoff  = 50 * time.Millisecond
)

// ErrUnreachable indicates that the store could not be reached.
var ErrUnreachable = errors.New("the store is unreachable")

type storeError struct {
	method, path string
	status       int
}

func (e *storeError) Error() string {
	return fmt.Sprintf("the store answered %d to %s %s", e.status, e.method, e.path)
}

// Status returns the store's HTTP error status, or zero for other errors.
func Status(err error) int {
	var se *storeError
	if errors.As(err, &se) {
		return se.status
	}
	return 0
}

type store struct {
	cfg    StoreConfig
	base   string
	client *http.Client

	mu      sync.Mutex
	token   string
	expires time.Time
}

// New constructs the store adapter with verified TLS and no redirects.
func New(deps Deps) (Service, error) {
	cfg := deps.Config
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if cfg.CAFile != "" {
		pem, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, fmt.Errorf("reading store.ca_file: %w", err)
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("store.ca_file %s holds no certificate", cfg.CAFile)
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	return &store{
		cfg:  cfg,
		base: strings.TrimRight(cfg.Address, "/") + "/v1/",
		client: &http.Client{Transport: transport, Timeout: storeTimeout,
			// A redirect would carry the store token to another address.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

// LoginAuth holds the token and lease returned by a store login.
type LoginAuth struct {
	ClientToken   string `json:"client_token"`
	LeaseDuration int64  `json:"lease_duration"`
}

// login presents a service-account token to a role. OpenBao verifies its
// signature, expiry, audience and subject against the role.
func (s *store) Login(ctx context.Context, mount, role, jwt string) (LoginAuth, error) {
	var out struct {
		Auth LoginAuth `json:"auth"`
	}
	err := s.send(ctx, "", http.MethodPost, "auth/"+mount+"/login", map[string]any{"role": role, "jwt": jwt}, &out)
	if err == nil && out.Auth.ClientToken == "" {
		err = errors.New("the store's login returned no token")
	}
	return out.Auth, err
}

func (s *store) ownToken(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token != "" && time.Now().Before(s.expires) {
		return s.token, nil
	}
	jwt, err := os.ReadFile(s.cfg.JWTFile)
	if err != nil {
		return "", fmt.Errorf("reading the writer's service-account token: %w", err)
	}
	auth, err := s.Login(ctx, s.cfg.AuthMount, s.cfg.Role, strings.TrimSpace(string(jwt)))
	if err != nil {
		return "", fmt.Errorf("the writer cannot log in as %q: %w", s.cfg.Role, err)
	}
	s.token = auth.ClientToken
	s.expires = time.Now().Add(time.Duration(auth.LeaseDuration)*time.Second - 30*time.Second)
	return s.token, nil
}

func (s *store) forget(stale string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token == stale {
		s.token = ""
	}
}

// do calls the store as the writer, logging in again once on a 403.
func (s *store) Do(ctx context.Context, method, path string, in map[string]any, out any) error {
	wait := storeBackoff
	relogged := false
	for attempt := 1; ; attempt++ {
		token, err := s.ownToken(ctx)
		if err != nil {
			return err
		}
		err = s.send(ctx, token, method, path, in, out)
		switch status := Status(err); {
		case status == http.StatusForbidden && !relogged:
			relogged = true
			s.forget(token)
			continue
		case status < 500 || attempt >= storeAttempts || method == http.MethodPost:
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(wait):
		}
		wait *= 2
	}
}

// Close releases idle store connections.
func (s *store) Close() { s.client.CloseIdleConnections() }

func (s *store) send(ctx context.Context, token, method, path string, in map[string]any, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+path, body)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("X-Vault-Token", token)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return &storeError{method: method, path: path, status: resp.StatusCode}
	}
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out); err != nil {
		return fmt.Errorf("decoding the store's answer to %s %s: %w", method, path, err)
	}
	return nil
}

// read returns a path's data.
func (s *store) Read(ctx context.Context, path string) (map[string]any, error) {
	var out struct {
		Data map[string]any `json:"data"`
	}
	err := s.Do(ctx, http.MethodGet, path, nil, &out)
	return out.Data, err
}

// list returns the keys under a path; nothing there is an empty list.
func (s *store) List(ctx context.Context, path string) ([]string, error) {
	var out struct {
		Data struct {
			Keys []string `json:"keys"`
		} `json:"data"`
	}
	err := s.Do(ctx, "LIST", path, nil, &out)
	if Status(err) == http.StatusNotFound {
		return nil, nil
	}
	return out.Data.Keys, err
}

func (s *store) Write(ctx context.Context, path string, body map[string]any) error {
	return s.Do(ctx, http.MethodPut, path, body, nil)
}

// remove deletes a path; one that is already gone is not an error.
func (s *store) Remove(ctx context.Context, path string) error {
	err := s.Do(ctx, http.MethodDelete, path, nil, nil)
	if Status(err) == http.StatusNotFound {
		return nil
	}
	return err
}

// authMounts lists the auth mount names, without trailing slashes.
func (s *store) AuthMounts(ctx context.Context) ([]string, error) {
	data, err := s.Read(ctx, "sys/auth")
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(data))
	for name := range data {
		out = append(out, strings.TrimSuffix(name, "/"))
	}
	return out, nil
}
