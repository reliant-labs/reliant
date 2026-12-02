// Copyright (c) 2025 Reliant Labs
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/reliant-labs/forge/pkg/oauth2"
	"github.com/reliant-labs/forge/pkg/observe"

	"github.com/reliant-labs/reliant/internal/connections/mcpauth"
)

// -oauth signs a developer in to a server that refuses an anonymous
// tools/list (Attio) the way the MCP authorization spec describes, and the
// way the Connections broker does for an `mcp_oauth` manifest (design §7):
// discovery and client registration through mcpauth, then an
// authorization-code + PKCE flow with the RFC 8707 resource. The redirect is
// a loopback listener (RFC 8252), so it runs on a developer's machine, never
// on a server. The token is used for the one tools/list and then dropped:
// it is never printed, written or stored.

// oauthConfig is what the sign-in takes from the manifest's mcp_oauth method
// (or from flags, without a manifest).
type oauthConfig struct {
	// AuthorizationServer is the pinned issuer; "" takes the first the
	// resource's metadata lists.
	AuthorizationServer string
	// Scopes requested; empty falls back to the 401's scope hint, then to
	// the server's scopes_supported (design §7.5).
	Scopes []string
	// OmitResource is `resource: omit`: no RFC 8707 resource parameter.
	OmitResource    bool
	AuthorizeParams map[string]string
}

// signIn runs the loopback flow.
type signIn struct {
	// hc makes every request to the vendor; nil uses a netguard-guarded
	// client for discovery and registration and a bounded default for the
	// token exchange.
	hc *http.Client
	// openURL sends the developer's browser to the authorization URL; it
	// has already been printed to out, so a failure is not fatal.
	openURL func(string) error
	out     io.Writer
	// timeout bounds the wait for the browser to come back.
	timeout time.Duration
}

// clientName is what the authorization server shows the developer on its
// consent screen.
const clientName = "Reliant MCP snapshot (developer sign-in)"

// token returns an access token for mcpURL.
func (s signIn) token(ctx context.Context, integrationID, mcpURL string, cfg oauthConfig) (string, error) {
	meta, err := mcpauth.NewDiscoverer(s.hc, mcpauth.DefaultTTL).Discover(ctx, mcpURL, cfg.AuthorizationServer)
	if err != nil {
		return "", err
	}
	scopes := cfg.Scopes
	if len(scopes) == 0 {
		scopes = strings.Fields(meta.ScopeHint)
	}
	if len(scopes) == 0 {
		scopes = meta.ScopesSupported
	}
	if err := meta.CheckScopes(scopes); err != nil {
		return "", err
	}

	cb, err := listenLoopback()
	if err != nil {
		return "", err
	}
	defer cb.close()

	if integrationID == "" {
		integrationID = "mcpsnapshot"
	}
	// DCR only: a CIMD client_id is a document Reliant serves from its
	// public URL, and a preregistered client is the deployment's, neither of
	// which a developer's machine has. The registration lives in memory for
	// this one run; the server keeps an orphan public client with no tokens.
	reg, err := mcpauth.NewRegistrar(&memoryStore{}, s.hc).Client(ctx, mcpauth.ClientRequest{
		IntegrationID: integrationID,
		RedirectURI:   cb.redirectURI,
		Meta:          meta,
		Order:         []string{mcpauth.MethodDCR},
		ClientName:    clientName,
		ClientURI:     "https://reliantlabs.io",
		Scopes:        scopes,
	})
	if err != nil {
		return "", err
	}

	verifier, err := oauth2.NewVerifier()
	if err != nil {
		return "", err
	}
	state, err := oauth2.NewState()
	if err != nil {
		return "", err
	}
	resource := url.Values{}
	if !cfg.OmitResource {
		resource.Set("resource", mcpURL)
	}
	extra := url.Values{}
	for k, v := range cfg.AuthorizeParams {
		extra.Set(k, v)
	}
	for k, v := range resource {
		extra[k] = v
	}
	authorizeURL, err := oauth2.AuthRequest{
		Endpoint:    reg.AuthorizationEndpoint,
		ClientID:    reg.ClientID,
		RedirectURI: cb.redirectURI,
		Scopes:      scopes,
		State:       state,
		Challenge:   verifier.Challenge(),
		Extra:       extra,
	}.URL()
	if err != nil {
		return "", err
	}

	cb.serve(state, meta.Issuer)
	if s.out != nil {
		fmt.Fprintf(s.out, "mcpsnapshot: sign in to %s in your browser. If it does not open, visit:\n    %s\n", meta.Issuer, authorizeURL)
	}
	if s.openURL != nil {
		_ = s.openURL(authorizeURL)
	}
	code, err := cb.wait(ctx, s.timeout)
	if err != nil {
		return "", err
	}

	req := oauth2.TokenRequest{
		Endpoint:    reg.TokenEndpoint,
		ClientID:    reg.ClientID,
		RedirectURI: cb.redirectURI,
		Code:        code,
		Verifier:    verifier,
		Extra:       resource,
	}
	var doer oauth2.HTTPDoer
	if s.hc != nil {
		doer = s.hc
	}
	var secret string
	_ = reg.ClientSecret.Use(func(b []byte) error { secret = string(b); return nil })
	switch reg.TokenAuthMethod {
	case mcpauth.AuthNone:
	case mcpauth.AuthClientSecretPost:
		req.ClientSecret = secret
	case mcpauth.AuthClientSecretBasic:
		doer = basicAuth{next: doer, id: reg.ClientID, secret: secret}
	default:
		return "", fmt.Errorf("token endpoint auth method %q is not supported", reg.TokenAuthMethod)
	}
	tok, err := (&oauth2.Exchanger{Client: doer, UserAgent: "reliant-mcpsnapshot"}).Exchange(ctx, req)
	if err != nil {
		return "", fmt.Errorf("token exchange: %w", err)
	}
	return tok.AccessToken, nil
}

// basicAuth sends the client credentials as client_secret_basic (RFC 6749
// §2.3.1: each form-encoded, then joined).
type basicAuth struct {
	next       oauth2.HTTPDoer
	id, secret string
}

func (b basicAuth) Do(r *http.Request) (*http.Response, error) {
	r.SetBasicAuth(url.QueryEscape(b.id), url.QueryEscape(b.secret))
	if b.next == nil {
		return observe.NewHTTPClient(observe.HTTPClientOptions{Timeout: oauth2.DefaultExchangeTimeout}).Do(r)
	}
	return b.next.Do(r)
}

// loopback is the redirect target: a listener on 127.0.0.1 at a port the OS
// picks, bound before registration because a DCR client registers its exact
// redirect URI. It delivers the first callback whose state matches.
type loopback struct {
	redirectURI string
	listener    net.Listener
	srv         *http.Server
	results     chan callback
}

type callback struct {
	code string
	err  error
}

func listenLoopback() (*loopback, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("start the sign-in callback listener: %w", err)
	}
	return &loopback{
		redirectURI: fmt.Sprintf("http://127.0.0.1:%d/callback", l.Addr().(*net.TCPAddr).Port),
		listener:    l,
		results:     make(chan callback, 1),
	}, nil
}

func (cb *loopback) serve(state, issuer string) {
	deliver := func(c callback) {
		select {
		case cb.results <- c:
		default: // only the first callback counts
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		// State first: until it matches, nothing in the request came from
		// this flow (any local process can reach the listener).
		if err := oauth2.CompareState(state, q.Get("state")); err != nil {
			http.Error(w, "state mismatch", http.StatusBadRequest)
			deliver(callback{err: fmt.Errorf("sign-in callback rejected: %w", err)})
			return
		}
		// RFC 9207: a server that names itself must be the one we asked.
		if iss := q.Get("iss"); iss != "" && iss != issuer {
			http.Error(w, "issuer mismatch", http.StatusBadRequest)
			deliver(callback{err: fmt.Errorf("sign-in callback came from issuer %q, not %q", iss, issuer)})
			return
		}
		if code := q.Get("error"); code != "" {
			http.Error(w, "sign-in failed: "+code, http.StatusBadRequest)
			deliver(callback{err: &oauth2.Error{Code: code, Description: q.Get("error_description")}})
			return
		}
		code := q.Get("code")
		if code == "" {
			http.Error(w, "no code", http.StatusBadRequest)
			deliver(callback{err: errors.New("the sign-in callback carried no code")})
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "Signed in. You can close this tab; mcpsnapshot is fetching the tools.\n")
		deliver(callback{code: code})
	})
	cb.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = cb.srv.Serve(cb.listener) }()
}

func (cb *loopback) wait(ctx context.Context, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case c := <-cb.results:
		return c.code, c.err
	case <-timer.C:
		return "", fmt.Errorf("timed out after %s waiting for the browser to come back", timeout)
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (cb *loopback) close() {
	if cb.srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = cb.srv.Shutdown(ctx)
	}
	_ = cb.listener.Close()
}

// memoryStore is an mcpauth.Store for one run: nothing outlives the process.
type memoryStore struct {
	mu   sync.Mutex
	regs []*mcpauth.Registration
}

func (m *memoryStore) Active(_ context.Context, integrationID, issuer, redirectURI string) (*mcpauth.Registration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.regs {
		if r.IntegrationID == integrationID && r.Issuer == issuer && r.RedirectURI == redirectURI {
			return r, nil
		}
	}
	return nil, mcpauth.ErrNotFound
}

func (m *memoryStore) ByClientID(_ context.Context, integrationID, clientID string) (*mcpauth.Registration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.regs {
		if r.IntegrationID == integrationID && r.ClientID == clientID {
			return r, nil
		}
	}
	return nil, mcpauth.ErrNotFound
}

func (m *memoryStore) Create(_ context.Context, r *mcpauth.Registration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.regs = append(m.regs, r)
	return nil
}

func (m *memoryStore) Invalidate(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.regs = slices.DeleteFunc(m.regs, func(r *mcpauth.Registration) bool { return r.ID == id })
	return nil
}

// Locked runs fn directly: one process, one sign-in.
func (m *memoryStore) Locked(ctx context.Context, _ string, fn func(context.Context) error) error {
	return fn(ctx)
}
