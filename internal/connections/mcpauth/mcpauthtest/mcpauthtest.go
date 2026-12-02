// Copyright (c) 2025 Reliant Labs

// Package mcpauthtest is a fake hosted MCP server and the authorization
// server that protects it, laid out like Attio's: the MCP host answers an
// unauthenticated request with a 401 naming its protected-resource metadata,
// which names an authorization server on a different host. The AS serves RFC
// 8414 and OIDC metadata, dynamic registration, an auto-consenting
// /authorize, a PKCE- and resource-checking /token, and /revoke.
//
// Both hosts are netguardtest TLS servers on 127.0.0.1; Client trusts both
// and dials through a loopback-allowing netguard Guard.
//
//forge:exclude-contract: test support
package mcpauthtest

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
)

// Options shape the fake. The zero value is Attio's live shape: DCR, no
// CIMD, token auth none or client_secret_post, refresh tokens for
// offline_access, scopes openid offline_access mcp.
type Options struct {
	// Decoy also serves AS metadata on the MCP host, declaring the MCP host
	// as its issuer (Attio's quirk). Discovery must never use it.
	Decoy bool
	// IssuerMismatch makes the AS's own metadata declare another issuer.
	IssuerMismatch bool
	// CIMD advertises client_id_metadata_document_supported and accepts any
	// https client_id URL as a client (its document is not fetched).
	CIMD bool
	// NoRegistration omits registration_endpoint and refuses /register.
	NoRegistration bool
	// OIDCOnly serves only /.well-known/openid-configuration, so the RFC
	// 8414 location 404s.
	OIDCOnly bool
	// NoResourceMetadata answers the MCP 401 with a bare Bearer challenge, so
	// discovery falls back to the well-known locations.
	NoResourceMetadata bool
	// TokenAuthMethods is token_endpoint_auth_methods_supported; nil is
	// none and client_secret_post.
	TokenAuthMethods []string
	// Scopes is scopes_supported; nil is openid, offline_access, mcp.
	Scopes []string
	// RejectResource answers invalid_target to any authorize or token
	// request carrying an RFC 8707 resource.
	RejectResource bool
	// RequireResource answers invalid_target unless the resource is the
	// MCP URL.
	RequireResource bool
	// AccessTokenTTL is expires_in; zero is an hour.
	AccessTokenTTL time.Duration
	// PRM and ASMetadata edit the documents before they are served, for
	// cases the named options do not cover.
	PRM        func(map[string]any)
	ASMetadata func(map[string]any)
	// MCPHandler serves MCP requests that carry a valid access token; nil
	// answers 200 with an empty JSON object.
	MCPHandler http.Handler
}

// Client is a client the AS knows.
type Client struct {
	ClientID        string
	ClientSecret    string
	TokenAuthMethod string
	RedirectURIs    []string
	// Request is the registration request as received, for /register
	// clients.
	Request map[string]any
}

// Server is the fake. MCP is the resource host and AS the authorization
// server.
type Server struct {
	MCP *httptest.Server
	AS  *httptest.Server
	// MCPURL is the MCP endpoint (MCP.URL + "/mcp") and the PRM's resource.
	MCPURL string
	// Issuer is the AS's issuer, AS.URL.
	Issuer string

	t    testing.TB
	opts Options

	mu            sync.Mutex
	registerCalls int
	clients       map[string]*Client
	invalid       map[string]bool
	codes         map[string]*grant
	access        map[string]*grant
	refresh       map[string]*grant
	revoked       []string
	authorizeReqs []url.Values
	tokenReqs     []url.Values
	tokenErr      string
}

type grant struct {
	clientID, redirectURI, challenge, scope, resource string
	expires                                           time.Time
}

// NewAuthServer starts the fake; both hosts close when t ends.
func NewAuthServer(t testing.TB, opts Options) *Server {
	t.Helper()
	if opts.TokenAuthMethods == nil {
		opts.TokenAuthMethods = []string{"none", "client_secret_post"}
	}
	if opts.Scopes == nil {
		opts.Scopes = []string{"openid", "offline_access", "mcp"}
	}
	if opts.AccessTokenTTL == 0 {
		opts.AccessTokenTTL = time.Hour
	}
	s := &Server{
		t: t, opts: opts,
		clients: map[string]*Client{}, invalid: map[string]bool{},
		codes: map[string]*grant{}, access: map[string]*grant{}, refresh: map[string]*grant{},
	}
	asMux := http.NewServeMux()
	if !opts.OIDCOnly {
		asMux.HandleFunc("GET /.well-known/oauth-authorization-server", s.serveASMetadata)
	}
	asMux.HandleFunc("GET /.well-known/openid-configuration", s.serveASMetadata)
	asMux.HandleFunc("POST /register", s.serveRegister)
	asMux.HandleFunc("GET /authorize", s.serveAuthorize)
	asMux.HandleFunc("POST /token", s.serveToken)
	asMux.HandleFunc("POST /revoke", s.serveRevoke)
	s.AS = netguardtest.NewTLSServer(t, asMux)
	s.Issuer = s.AS.URL

	mcpMux := http.NewServeMux()
	mcpMux.HandleFunc("GET /.well-known/oauth-protected-resource", s.servePRM)
	mcpMux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", s.servePRM)
	if opts.Decoy {
		mcpMux.HandleFunc("GET /.well-known/oauth-authorization-server", s.serveDecoy)
	}
	mcpMux.HandleFunc("/mcp", s.serveMCP)
	s.MCP = netguardtest.NewTLSServer(t, mcpMux)
	s.MCPURL = s.MCP.URL + "/mcp"
	return s
}

// Client returns an http.Client that trusts both hosts and dials them
// through a loopback-allowing netguard Guard. It does not follow redirects.
func (s *Server) Client() *http.Client {
	pool := x509.NewCertPool()
	pool.AddCert(s.AS.Certificate())
	pool.AddCert(s.MCP.Certificate())
	tr := netguardtest.Guard().Transport()
	tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	return &http.Client{
		Transport:     tr,
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// RegisterCalls counts /register requests, successful or not.
func (s *Server) RegisterCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.registerCalls
}

// Clients returns every client the AS knows, registered or preregistered.
func (s *Server) Clients() []Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Client, 0, len(s.clients))
	for _, c := range s.clients {
		out = append(out, *c)
	}
	return out
}

// Preregister adds a client as if the vendor had issued it to the
// deployment. An empty secret is a public client.
func (s *Server) Preregister(clientID, secret, tokenAuthMethod string, redirectURIs ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clients[clientID] = &Client{ClientID: clientID, ClientSecret: secret, TokenAuthMethod: tokenAuthMethod, RedirectURIs: redirectURIs}
}

// InvalidateClient makes the AS answer invalid_client for a client from now
// on, as a vendor does after deleting it.
func (s *Server) InvalidateClient(clientID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalid[clientID] = true
}

// FailToken makes every later /token request answer the OAuth error code
// (invalid_client, invalid_target, invalid_grant, …); "" stops it.
func (s *Server) FailToken(code string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokenErr = code
}

// AuthorizeRequests and TokenRequests are the query and form of every
// /authorize and /token request, in order.
func (s *Server) AuthorizeRequests() []url.Values {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.authorizeReqs)
}

// TokenRequests: see AuthorizeRequests.
func (s *Server) TokenRequests() []url.Values {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.tokenReqs)
}

// Revoked lists every token sent to /revoke.
func (s *Server) Revoked() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.revoked)
}

// ValidAccessToken reports whether tok is a live access token this AS issued.
func (s *Server) ValidAccessToken(tok string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.access[tok]
	return ok && time.Now().Before(g.expires) && !s.invalid[g.clientID] && !slices.Contains(s.revoked, tok)
}

// Consent follows an authorize URL as a consenting user would and returns
// the redirect it ends in (the callback, with code and state, or an error).
func (s *Server) Consent(ctx context.Context, authorizeURL string) (*url.URL, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, authorizeURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.Client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		return nil, fmt.Errorf("mcpauthtest: authorize answered HTTP %d", resp.StatusCode)
	}
	return url.Parse(resp.Header.Get("Location"))
}

func (s *Server) servePRM(w http.ResponseWriter, _ *http.Request) {
	doc := map[string]any{
		"resource":                 s.MCPURL,
		"authorization_servers":    []string{s.Issuer},
		"scopes_supported":         s.opts.Scopes,
		"bearer_methods_supported": []string{"header"},
	}
	if s.opts.PRM != nil {
		s.opts.PRM(doc)
	}
	writeJSON(w, http.StatusOK, doc)
}

func (s *Server) asMetadata(issuer string) map[string]any {
	doc := map[string]any{
		"issuer":                                issuer,
		"authorization_endpoint":                s.Issuer + "/authorize",
		"token_endpoint":                        s.Issuer + "/token",
		"revocation_endpoint":                   s.Issuer + "/revoke",
		"code_challenge_methods_supported":      []string{"S256"},
		"scopes_supported":                      s.opts.Scopes,
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"response_types_supported":              []string{"code"},
		"token_endpoint_auth_methods_supported": s.opts.TokenAuthMethods,
	}
	if !s.opts.NoRegistration {
		doc["registration_endpoint"] = s.Issuer + "/register"
	}
	if s.opts.CIMD {
		doc["client_id_metadata_document_supported"] = true
	}
	return doc
}

func (s *Server) serveASMetadata(w http.ResponseWriter, _ *http.Request) {
	issuer := s.Issuer
	if s.opts.IssuerMismatch {
		issuer = "https://lookalike.example.com"
	}
	doc := s.asMetadata(issuer)
	if s.opts.ASMetadata != nil {
		s.opts.ASMetadata(doc)
	}
	writeJSON(w, http.StatusOK, doc)
}

// serveDecoy is Attio's mcp.attio.com copy: the AS's endpoints, but the MCP
// host as issuer.
func (s *Server) serveDecoy(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.asMetadata(s.MCP.URL))
}

func (s *Server) serveMCP(w http.ResponseWriter, r *http.Request) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || !s.ValidAccessToken(tok) {
		challenge := `Bearer resource_metadata="` + s.MCP.URL + `/.well-known/oauth-protected-resource", scope="` + strings.Join(s.opts.Scopes, " ") + `"`
		if s.opts.NoResourceMetadata {
			challenge = `Bearer realm="mcp"`
		}
		w.Header().Set("WWW-Authenticate", challenge)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"statusCode": 401, "error": "Unauthorized"})
		return
	}
	if s.opts.MCPHandler != nil {
		s.opts.MCPHandler.ServeHTTP(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (s *Server) serveRegister(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.registerCalls++
	s.mu.Unlock()
	if s.opts.NoRegistration {
		http.NotFound(w, r)
		return
	}
	var req map[string]any
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "body is not JSON")
		return
	}
	var redirects []string
	if list, ok := req["redirect_uris"].([]any); ok {
		for _, v := range list {
			if s, ok := v.(string); ok {
				redirects = append(redirects, s)
			}
		}
	}
	if len(redirects) == 0 {
		oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uris is required")
		return
	}
	method, _ := req["token_endpoint_auth_method"].(string)
	if method == "" {
		method = "client_secret_basic"
	}
	if !slices.Contains(s.opts.TokenAuthMethods, method) {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "unsupported token_endpoint_auth_method")
		return
	}
	c := &Client{ClientID: "dcr_" + randomHex(8), TokenAuthMethod: method, RedirectURIs: redirects, Request: req}
	resp := map[string]any{
		"client_id":                  c.ClientID,
		"client_id_issued_at":        time.Now().Unix(),
		"redirect_uris":              redirects,
		"token_endpoint_auth_method": method,
		"grant_types":                req["grant_types"],
		"response_types":             req["response_types"],
	}
	if method != "none" {
		c.ClientSecret = randomHex(16)
		resp["client_secret"] = c.ClientSecret
		resp["client_secret_expires_at"] = 0
	}
	s.mu.Lock()
	s.clients[c.ClientID] = c
	s.mu.Unlock()
	writeJSON(w, http.StatusCreated, resp)
}

// client resolves a client_id: a known client, or with CIMD on an https URL.
func (s *Server) client(id string) (*Client, bool) {
	if c, ok := s.clients[id]; ok {
		return c, true
	}
	if u, err := url.Parse(id); s.opts.CIMD && err == nil && u.Scheme == "https" && u.Path != "" {
		return &Client{ClientID: id, TokenAuthMethod: "none"}, true
	}
	return nil, false
}

func (s *Server) resourceError(resource string) bool {
	return (s.opts.RejectResource && resource != "") || (s.opts.RequireResource && resource != s.MCPURL)
}

func (s *Server) serveAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.authorizeReqs = append(s.authorizeReqs, q)
	c, ok := s.client(q.Get("client_id"))
	if !ok || s.invalid[q.Get("client_id")] {
		http.Error(w, "unknown client", http.StatusBadRequest)
		return
	}
	redirect := q.Get("redirect_uri")
	if len(c.RedirectURIs) > 0 && !slices.Contains(c.RedirectURIs, redirect) {
		http.Error(w, "redirect_uri not registered", http.StatusBadRequest)
		return
	}
	back, err := url.Parse(redirect)
	if err != nil || redirect == "" {
		http.Error(w, "bad redirect_uri", http.StatusBadRequest)
		return
	}
	v := url.Values{"state": {q.Get("state")}, "iss": {s.Issuer}}
	switch {
	case q.Get("response_type") != "code":
		v.Set("error", "unsupported_response_type")
	case q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "":
		v.Set("error", "invalid_request")
		v.Set("error_description", "PKCE S256 is required")
	case s.resourceError(q.Get("resource")):
		v.Set("error", "invalid_target")
	default:
		code := randomHex(16)
		s.codes[code] = &grant{
			clientID: c.ClientID, redirectURI: redirect, challenge: q.Get("code_challenge"),
			scope: q.Get("scope"), resource: q.Get("resource"),
		}
		v.Set("code", code)
	}
	back.RawQuery = v.Encode()
	http.Redirect(w, r, back.String(), http.StatusFound) //nolint:gosec // G710: a fake AS redirecting to the client's own redirect_uri is what /authorize does
}

func (s *Server) serveToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "bad form")
		return
	}
	form := r.PostForm
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokenReqs = append(s.tokenReqs, form)
	if s.tokenErr != "" {
		oauthError(w, http.StatusBadRequest, s.tokenErr, "forced by the test")
		return
	}
	c, ok := s.authenticate(r, form)
	if !ok {
		oauthError(w, http.StatusUnauthorized, "invalid_client", "client authentication failed")
		return
	}
	if s.resourceError(form.Get("resource")) {
		oauthError(w, http.StatusBadRequest, "invalid_target", "resource refused")
		return
	}
	var g *grant
	switch form.Get("grant_type") {
	case "authorization_code":
		g = s.codes[form.Get("code")]
		delete(s.codes, form.Get("code"))
		if g == nil || g.clientID != c.ClientID || g.redirectURI != form.Get("redirect_uri") {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "unknown code")
			return
		}
		sum := sha256.Sum256([]byte(form.Get("code_verifier")))
		if base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "PKCE verification failed")
			return
		}
		if form.Get("resource") != g.resource {
			oauthError(w, http.StatusBadRequest, "invalid_target", "resource differs from the authorization request")
			return
		}
	case "refresh_token":
		g = s.refresh[form.Get("refresh_token")]
		if g == nil || g.clientID != c.ClientID || slices.Contains(s.revoked, form.Get("refresh_token")) {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "unknown refresh token")
			return
		}
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "")
		return
	}
	access := "at_" + randomHex(16)
	s.access[access] = &grant{clientID: c.ClientID, scope: g.scope, resource: form.Get("resource"), expires: time.Now().Add(s.opts.AccessTokenTTL)}
	resp := map[string]any{
		"access_token": access,
		"token_type":   "Bearer",
		"expires_in":   int(s.opts.AccessTokenTTL / time.Second),
		"scope":        g.scope,
	}
	if form.Get("grant_type") == "refresh_token" {
		resp["refresh_token"] = form.Get("refresh_token")
	} else if slices.Contains(strings.Fields(g.scope), "offline_access") {
		rt := "rt_" + randomHex(16)
		s.refresh[rt] = &grant{clientID: c.ClientID, scope: g.scope, resource: g.resource}
		resp["refresh_token"] = rt
	}
	writeJSON(w, http.StatusOK, resp)
}

// authenticate checks the token request's client auth against how the
// client registered. Called with s.mu held.
func (s *Server) authenticate(r *http.Request, form url.Values) (*Client, bool) {
	id, secret, basic := r.BasicAuth()
	if !basic {
		id, secret = form.Get("client_id"), form.Get("client_secret")
	}
	c, ok := s.client(id)
	if !ok || s.invalid[id] {
		return nil, false
	}
	switch c.TokenAuthMethod {
	case "none":
		return c, !basic && secret == ""
	case "client_secret_post":
		return c, !basic && secret != "" && secret == c.ClientSecret
	case "client_secret_basic":
		return c, basic && secret != "" && secret == c.ClientSecret
	}
	return nil, false
}

func (s *Server) serveRevoke(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "bad form")
		return
	}
	s.mu.Lock()
	s.revoked = append(s.revoked, r.PostForm.Get("token"))
	s.mu.Unlock()
	w.WriteHeader(http.StatusOK)
}

func oauthError(w http.ResponseWriter, status int, code, desc string) {
	writeJSON(w, status, map[string]any{"error": code, "error_description": desc})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
