// Copyright (c) 2025 Reliant Labs

package mcpauth_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/connections/mcpauth"
	"github.com/reliant-labs/reliant/internal/connections/mcpauth/mcpauthtest"
)

// recorder counts the requests a client sends, by path.
type recorder struct {
	base http.RoundTripper
	mu   sync.Mutex
	hits []string
}

func (r *recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	r.hits = append(r.hits, req.Method+" "+req.URL.Host+req.URL.Path)
	r.mu.Unlock()
	return r.base.RoundTrip(req)
}

func (r *recorder) paths() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.hits...)
}

func (r *recorder) count(substr string) int {
	n := 0
	for _, h := range r.paths() {
		if strings.Contains(h, substr) {
			n++
		}
	}
	return n
}

func (r *recorder) exact(hit string) int {
	n := 0
	for _, h := range r.paths() {
		if h == hit {
			n++
		}
	}
	return n
}

func recordingClient(srv *mcpauthtest.Server) (*http.Client, *recorder) {
	c := srv.Client()
	rec := &recorder{base: c.Transport}
	c.Transport = rec
	return c, rec
}

func discover(t *testing.T, srv *mcpauthtest.Server, pinned string) (*mcpauth.Metadata, error) {
	t.Helper()
	return mcpauth.NewDiscoverer(srv.Client(), 0).Discover(context.Background(), srv.MCPURL, pinned)
}

// Attio's live layout: the MCP host serves a decoy AS document declaring
// itself as issuer. Discovery follows the protected-resource document to the
// real AS and never reads the decoy.
func TestDiscoverFollowsProtectedResourceNotTheDecoy(t *testing.T) {
	srv := mcpauthtest.NewAuthServer(t, mcpauthtest.Options{Decoy: true})
	c, rec := recordingClient(srv)

	meta, err := mcpauth.NewDiscoverer(c, 0).Discover(context.Background(), srv.MCPURL, "")
	require.NoError(t, err)
	require.Equal(t, srv.Issuer, meta.Issuer)
	require.NotEqual(t, srv.MCP.URL, meta.Issuer)
	require.Equal(t, srv.MCPURL, meta.Resource)
	require.Equal(t, srv.Issuer+"/authorize", meta.AuthorizationEndpoint)
	require.Equal(t, srv.Issuer+"/token", meta.TokenEndpoint)
	require.Equal(t, srv.Issuer+"/revoke", meta.RevocationEndpoint)
	require.Equal(t, srv.Issuer+"/register", meta.RegistrationEndpoint)
	require.False(t, meta.CIMDSupported)
	require.Equal(t, []string{"none", "client_secret_post"}, meta.TokenAuthMethods)
	require.Equal(t, []string{"openid", "offline_access", "mcp"}, meta.ScopesSupported)
	require.Equal(t, "openid offline_access mcp", meta.ScopeHint)

	mcpHost := strings.TrimPrefix(srv.MCP.URL, "https://")
	require.Zero(t, rec.count(mcpHost+"/.well-known/oauth-authorization-server"), "the decoy was fetched: %v", rec.paths())
}

// Pinning the MCP host, which serves the decoy, is refused: it is not an
// authorization server the resource lists.
func TestDiscoverPinnedIssuer(t *testing.T) {
	srv := mcpauthtest.NewAuthServer(t, mcpauthtest.Options{Decoy: true})

	meta, err := discover(t, srv, srv.Issuer+"/")
	require.NoError(t, err)
	require.Equal(t, srv.Issuer, meta.Issuer)

	for _, pinned := range []string{srv.MCP.URL, "https://other.example.com"} {
		_, err = discover(t, srv, pinned)
		require.ErrorIs(t, err, mcpauth.ErrPinnedIssuerAbsent, pinned)
		require.ErrorIs(t, err, mcpauth.ErrDiscovery)
	}
}

func TestDiscoverPinnedIssuerPicksFromList(t *testing.T) {
	var issuer string
	srv := mcpauthtest.NewAuthServer(t, mcpauthtest.Options{PRM: func(doc map[string]any) {
		doc["authorization_servers"] = []string{"https://first.example.com", issuer}
	}})
	issuer = srv.Issuer

	meta, err := discover(t, srv, srv.Issuer)
	require.NoError(t, err)
	require.Equal(t, srv.Issuer, meta.Issuer)
}

func TestDiscoverIssuerMismatch(t *testing.T) {
	srv := mcpauthtest.NewAuthServer(t, mcpauthtest.Options{IssuerMismatch: true})
	_, err := discover(t, srv, "")
	require.ErrorIs(t, err, mcpauth.ErrIssuerMismatch)
}

func TestDiscoverWithoutChallengeTriesPathSuffixedFirst(t *testing.T) {
	srv := mcpauthtest.NewAuthServer(t, mcpauthtest.Options{NoResourceMetadata: true, Decoy: true})
	c, rec := recordingClient(srv)

	meta, err := mcpauth.NewDiscoverer(c, 0).Discover(context.Background(), srv.MCPURL, "")
	require.NoError(t, err)
	require.Equal(t, srv.Issuer, meta.Issuer)
	require.Empty(t, meta.ScopeHint)
	mcpHost := strings.TrimPrefix(srv.MCP.URL, "https://")
	require.Equal(t, 1, rec.exact("GET "+mcpHost+"/.well-known/oauth-protected-resource/mcp"))
	require.Zero(t, rec.exact("GET "+mcpHost+"/.well-known/oauth-protected-resource"), "the root is only a fallback")
	require.Zero(t, rec.count(mcpHost+"/.well-known/oauth-authorization-server"))
}

func TestDiscoverWithoutChallengeFallsBackToRoot(t *testing.T) {
	srv := mcpauthtest.NewAuthServer(t, mcpauthtest.Options{NoResourceMetadata: true})
	// A resource URL whose path-suffixed location the fake does not serve.
	_, err := mcpauth.NewDiscoverer(srv.Client(), 0).Discover(context.Background(), srv.MCP.URL+"/other", "")
	// The root document names /mcp as the resource, so it is found and then
	// refused for naming another resource.
	require.ErrorIs(t, err, mcpauth.ErrResourceMismatch)
}

func TestDiscoverOIDCFallback(t *testing.T) {
	srv := mcpauthtest.NewAuthServer(t, mcpauthtest.Options{OIDCOnly: true})
	meta, err := discover(t, srv, "")
	require.NoError(t, err)
	require.Equal(t, srv.Issuer, meta.Issuer)
}

func TestDiscoverResourceMismatch(t *testing.T) {
	srv := mcpauthtest.NewAuthServer(t, mcpauthtest.Options{PRM: func(doc map[string]any) {
		doc["resource"] = "https://elsewhere.example.com/mcp"
	}})
	_, err := discover(t, srv, "")
	require.ErrorIs(t, err, mcpauth.ErrResourceMismatch)
}

func TestDiscoverResourceNormalised(t *testing.T) {
	var mcpURL string
	srv := mcpauthtest.NewAuthServer(t, mcpauthtest.Options{PRM: func(doc map[string]any) {
		doc["resource"] = strings.Replace(mcpURL, "https://", "HTTPS://", 1) + "/"
	}})
	mcpURL = srv.MCPURL
	_, err := discover(t, srv, "")
	require.NoError(t, err)
}

func TestDiscoverRefusesInsecureAndOffOriginEndpoints(t *testing.T) {
	cases := map[string]struct {
		opts func() mcpauthtest.Options
		want error
	}{
		"http token endpoint": {func() mcpauthtest.Options {
			return mcpauthtest.Options{ASMetadata: func(d map[string]any) { d["token_endpoint"] = "http://127.0.0.1/token" }}
		}, mcpauth.ErrInsecureURL},
		"http registration endpoint": {func() mcpauthtest.Options {
			return mcpauthtest.Options{ASMetadata: func(d map[string]any) { d["registration_endpoint"] = "http://127.0.0.1/register" }}
		}, mcpauth.ErrInsecureURL},
		"token endpoint off origin": {func() mcpauthtest.Options {
			return mcpauthtest.Options{ASMetadata: func(d map[string]any) { d["token_endpoint"] = "https://attacker.example.com/token" }}
		}, mcpauth.ErrEndpointOffOrigin},
		"http authorization server": {func() mcpauthtest.Options {
			return mcpauthtest.Options{PRM: func(d map[string]any) { d["authorization_servers"] = []string{"http://127.0.0.1:1"} }}
		}, mcpauth.ErrInsecureURL},
		"no S256": {func() mcpauthtest.Options {
			return mcpauthtest.Options{ASMetadata: func(d map[string]any) { d["code_challenge_methods_supported"] = []string{"plain"} }}
		}, mcpauth.ErrUnsupportedServer},
		"no code challenge methods": {func() mcpauthtest.Options {
			return mcpauthtest.Options{ASMetadata: func(d map[string]any) { delete(d, "code_challenge_methods_supported") }}
		}, mcpauth.ErrUnsupportedServer},
		"no authorization_code grant": {func() mcpauthtest.Options {
			return mcpauthtest.Options{ASMetadata: func(d map[string]any) { d["grant_types_supported"] = []string{"client_credentials"} }}
		}, mcpauth.ErrUnsupportedServer},
		"no authorization servers": {func() mcpauthtest.Options {
			return mcpauthtest.Options{PRM: func(d map[string]any) { delete(d, "authorization_servers") }}
		}, mcpauth.ErrUnsupportedServer},
		"oversized metadata": {func() mcpauthtest.Options {
			return mcpauthtest.Options{PRM: func(d map[string]any) { d["padding"] = strings.Repeat("x", 70<<10) }}
		}, mcpauth.ErrDocumentTooLarge},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv := mcpauthtest.NewAuthServer(t, tc.opts())
			_, err := discover(t, srv, "")
			require.ErrorIs(t, err, tc.want)
		})
	}
}

func TestDiscoverRefusesHTTPResource(t *testing.T) {
	_, err := mcpauth.NewDiscoverer(nil, 0).Discover(context.Background(), "http://mcp.example.com/mcp", "")
	require.ErrorIs(t, err, mcpauth.ErrInsecureURL)
}

func TestDiscoverCachesAndCollapsesLookups(t *testing.T) {
	srv := mcpauthtest.NewAuthServer(t, mcpauthtest.Options{})
	c, rec := recordingClient(srv)
	var now atomic.Int64
	now.Store(time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC).UnixNano())
	d := mcpauth.NewDiscoverer(c, time.Hour)
	d.SetClock(func() time.Time { return time.Unix(0, now.Load()) })

	errs := make(chan error, 20)
	for range 20 {
		go func() {
			meta, err := d.Discover(context.Background(), srv.MCPURL, "")
			if err == nil && meta.Issuer != srv.Issuer {
				err = errors.New("wrong issuer " + meta.Issuer)
			}
			errs <- err
		}()
	}
	for range 20 {
		require.NoError(t, <-errs)
	}
	require.Equal(t, 1, rec.count("POST "), "one initialize probe for 20 lookups: %v", rec.paths())

	// A caller mutating its copy does not corrupt the cache.
	meta, err := d.Discover(context.Background(), srv.MCPURL, "")
	require.NoError(t, err)
	meta.TokenAuthMethods[0] = "mutated"
	meta, err = d.Discover(context.Background(), srv.MCPURL, "")
	require.NoError(t, err)
	require.Equal(t, "none", meta.TokenAuthMethods[0])
	require.Equal(t, 1, rec.count("POST "))

	now.Add(int64(time.Hour))
	_, err = d.Discover(context.Background(), srv.MCPURL, "")
	require.NoError(t, err)
	require.Equal(t, 2, rec.count("POST "), "the TTL expired")
}

func TestDiscoverCachesFailuresForAMinute(t *testing.T) {
	srv := mcpauthtest.NewAuthServer(t, mcpauthtest.Options{IssuerMismatch: true})
	c, rec := recordingClient(srv)
	var now atomic.Int64
	d := mcpauth.NewDiscoverer(c, time.Hour)
	d.SetClock(func() time.Time { return time.Unix(0, now.Load()) })

	_, err := d.Discover(context.Background(), srv.MCPURL, "")
	require.ErrorIs(t, err, mcpauth.ErrIssuerMismatch)
	_, err = d.Discover(context.Background(), srv.MCPURL, "")
	require.ErrorIs(t, err, mcpauth.ErrIssuerMismatch)
	require.Equal(t, 1, rec.count("POST "))

	now.Add(int64(time.Minute))
	_, err = d.Discover(context.Background(), srv.MCPURL, "")
	require.ErrorIs(t, err, mcpauth.ErrIssuerMismatch)
	require.Equal(t, 2, rec.count("POST "))
}

func TestDiscoverCallerCancellationIsNotCached(t *testing.T) {
	srv := mcpauthtest.NewAuthServer(t, mcpauthtest.Options{})
	d := mcpauth.NewDiscoverer(srv.Client(), 0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := d.Discover(ctx, srv.MCPURL, "")
	require.ErrorIs(t, err, context.Canceled)

	meta, err := d.Discover(context.Background(), srv.MCPURL, "")
	require.NoError(t, err)
	require.Equal(t, srv.Issuer, meta.Issuer)
}

func TestBearerParams(t *testing.T) {
	cases := []struct {
		header string
		want   map[string]string
		ok     bool
	}{
		{`Bearer resource_metadata="https://mcp.attio.com/.well-known/oauth-protected-resource", scope="openid offline_access mcp"`,
			map[string]string{"resource_metadata": "https://mcp.attio.com/.well-known/oauth-protected-resource", "scope": "openid offline_access mcp"}, true},
		{`Basic realm="x", Bearer error=invalid_token, scope="a\"b"`, map[string]string{"error": "invalid_token", "scope": `a"b`}, true},
		{`bearer Resource_Metadata="u"`, map[string]string{"resource_metadata": "u"}, true},
		{`Bearer realm="mcp", DPoP algs="ES256"`, map[string]string{"realm": "mcp"}, true},
		{`Bearer`, map[string]string{}, true},
		{`Basic realm="x"`, nil, false},
		{``, nil, false},
	}
	for _, tc := range cases {
		got, ok := mcpauth.BearerParams(tc.header)
		require.Equal(t, tc.ok, ok, tc.header)
		if tc.ok {
			require.Equal(t, tc.want, got, tc.header)
		}
	}
}

func TestCheckScopes(t *testing.T) {
	m := &mcpauth.Metadata{Issuer: "https://as.example.com", ScopesSupported: []string{"openid", "mcp"}}
	require.ErrorIs(t, m.CheckScopes([]string{"mcp", "offline_access"}), mcpauth.ErrUnsupportedServer)
	require.NoError(t, m.CheckScopes([]string{"mcp"}))
	require.NoError(t, (&mcpauth.Metadata{}).CheckScopes([]string{"offline_access"}))
}
