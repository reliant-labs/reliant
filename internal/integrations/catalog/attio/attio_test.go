// Copyright (c) 2026 Reliant Labs

// Package attio_test pins the embedded `attio` manifest and its request
// executor: the token is only ever sent to api.attio.com, a caller's path
// reaches Attio exactly as rendered (never re-escaped) and can never move the
// request off the API, and Attio's errors read as what a person should do.
package attio_test

import (
	"context"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/attio"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
)

const (
	shippedOrigin = "https://api.attio.com"
	shippedBase   = shippedOrigin + "/v2"
	attioToken    = "attio-token-canary-51c2"
)

func shipped(t *testing.T) *reliantv1.IntegrationManifest {
	t.Helper()
	m, err := catalog.MustBuiltin().Manifest("attio", 1)
	require.NoError(t, err)
	return m
}

func action(t *testing.T, m *reliantv1.IntegrationManifest, id string) *reliantv1.ActionSpec {
	t.Helper()
	a, ok := manifest.Action(m, id)
	require.True(t, ok, id)
	return a
}

func TestAttioBaseURLIsAFixedLiteral(t *testing.T) {
	m := shipped(t)
	conn := m.GetConnection()
	assert.Equal(t, shippedBase, conn.GetBaseUrl())
	assert.Empty(t, conn.GetConnectionParams())
	assert.Empty(t, conn.GetAllowedHosts())
	assert.False(t, conn.GetAllowAnyPublicHost())
	assert.False(t, conn.GetAuthOptional())
	require.Len(t, conn.GetAuth(), 2)
	assert.Equal(t, manifest.AuthOAuth2, manifest.AuthKind(conn.GetAuth()[0]), "sign-in is listed first, so it is what the connect dialog offers first")
	o, ok := manifest.Method(conn, manifest.AuthOAuth2)
	require.True(t, ok)
	assert.Equal(t, "https://app.attio.com/authorize", o.GetOauth2().GetAuthorizeUrl())
	assert.Equal(t, "https://app.attio.com/oauth/token", o.GetOauth2().GetTokenUrl())
	assert.Equal(t, "S256", o.GetOauth2().GetPkce())
	assert.Empty(t, o.GetOauth2().GetScopes(), "Attio takes no scope parameter: an app's scopes are set in its developer console")
	assert.Equal(t, map[string]string{"token_level": "workspace"}, o.GetOauth2().GetAuthorizeParams())
	assert.Equal(t, "https://app.attio.com/oauth/revoke", o.GetOauth2().GetRevoke().GetUrl())
	assert.Equal(t, "POST", o.GetOauth2().GetRevoke().GetMethod())
	k, ok := manifest.Method(conn, manifest.AuthAPIKey)
	require.True(t, ok)
	assert.Equal(t, "Authorization", k.GetApiKey().GetName())
	assert.Equal(t, "Bearer ", k.GetApiKey().GetPrefix())
	for _, scope := range []string{"Records", "Object Configuration", "Notes", "User Management", "Read-write"} {
		assert.Contains(t, k.GetApiKey().GetLabel(), scope, "a person sets the key's access by the names Attio shows")
	}

	req := action(t, m, "request")
	assert.Equal(t, "go:"+attio.Executor, req.GetExecutor())
	assert.False(t, req.GetTool().GetExpose(), "a raw request is a workflow step, never an agent tool")
	assert.True(t, req.GetMutates())
	assert.Equal(t, manifest.PlacementServer, req.GetPlacement())
	require.NoError(t, httpaction.Executors().CheckManifests([]*reliantv1.IntegrationManifest{m}))

	evil := proto.Clone(m).(*reliantv1.IntegrationManifest)
	evil.Connection.BaseUrl = "https://evil.example.com/v2"
	require.Error(t, manifest.Validate(evil, manifest.TrustUser), "an author's copy cannot claim the curated id")
}

func TestCheckPath(t *testing.T) {
	for _, ok := range []string{
		"/objects/people/records?matching_attribute=email_addresses",
		"/objects/deals/records/9f1c0c1e-5a1b-4c8e-9a0e-1f2d3c4b5a69",
		"/objects/deals/attributes/stage/statuses?show_archived=true",
		"/notes",
		"/objects/people/records/a%40b",
	} {
		_, _, err := attio.CheckPath(ok)
		assert.NoError(t, err, ok)
	}
	for _, bad := range []string{
		"", "notes", "//evil.example.com/v2/notes", "/notes//x", "/../self", "/objects/./x", "/objects/%2e%2e/x",
		"/a%2Fb", "/a%5cb", "/a\\b", "/notes#frag", "/notes x", "https://evil.example.com/v2", "/{{ x }}",
		"/a%zz", strings.Repeat("/a", 1001),
	} {
		_, _, err := attio.CheckPath(bad)
		assert.Error(t, err, bad)
	}
}

type keyCred struct{}

func (keyCred) ConnectionID() string      { return "conn_attio" }
func (keyCred) Params() map[string]string { return nil }
func (keyCred) Scrub(s string) string     { return strings.ReplaceAll(s, attioToken, "[redacted]") }
func (keyCred) Apply(r *http.Request) error {
	r.Header.Set("Authorization", "Bearer "+attioToken)
	return nil
}

type credSource struct{}

func (credSource) Credential(context.Context, httpaction.CredentialRequest) (httpaction.Credential, error) {
	return keyCred{}, nil
}

type harness struct {
	t    *testing.T
	fake *httptest.Server
	mu   sync.Mutex
	reqs []*http.Request
	body []string
}

func newHarness(t *testing.T, status int, body string) *harness {
	t.Helper()
	hn := &harness{t: t}
	hn.fake = netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		hn.mu.Lock()
		hn.reqs = append(hn.reqs, r)
		hn.body = append(hn.body, string(b))
		hn.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	return hn
}

func (hn *harness) run(actionID string, params map[string]any) (*httpaction.Result, error) {
	hn.t.Helper()
	m := proto.Clone(shipped(hn.t)).(*reliantv1.IntegrationManifest)
	m.Connection.BaseUrl = hn.fake.URL + strings.TrimPrefix(m.Connection.BaseUrl, shippedOrigin)
	pool := x509.NewCertPool()
	pool.AddCert(hn.fake.Certificate())
	runner := httpaction.NewRunner(netguardtest.Guard()).WithRootCAs(pool)
	return runner.RunAuthenticated(context.Background(), m, action(hn.t, m, actionID), params,
		credSource{}, httpaction.CallSite{RunID: "run-1", NodeID: "n"})
}

// The CRM sync's rendered request reaches Attio as written: the path's
// escapes are kept (a record id is one segment), the query string is the
// rendered one, and the body is data, never a template.
func TestAttioRequestSendsTheRenderedCall(t *testing.T) {
	hn := newHarness(t, 200, `{"data": {"id": {"record_id": "r1"}}}`)
	res, err := hn.run("request", map[string]any{
		"method": "PUT",
		"path":   "/objects/people/records?matching_attribute=email_addresses",
		"body":   map[string]any{"data": map[string]any{"values": map[string]any{"name": "{{ secrets.X }} & co"}}},
	})
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	require.Len(t, hn.reqs, 1)
	r := hn.reqs[0]
	assert.Equal(t, "PUT", r.Method)
	assert.Equal(t, "/v2/objects/people/records", r.URL.Path)
	assert.Equal(t, "matching_attribute=email_addresses", r.URL.RawQuery)
	assert.Equal(t, "Bearer "+attioToken, r.Header.Get("Authorization"))
	assert.JSONEq(t, `{"data": {"values": {"name": "{{ secrets.X }} & co"}}}`, hn.body[0])
	assert.EqualValues(t, 200, res.Data["status"])
	assert.Equal(t, map[string]any{"data": map[string]any{"id": map[string]any{"record_id": "r1"}}}, res.Data["json"])

	hn = newHarness(t, 200, `{"data": []}`)
	res, err = hn.run("request", map[string]any{"method": "GET", "path": "/objects/deals/records/a%40b%20c", "body": map[string]any{"x": 1}})
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, "/v2/objects/deals/records/a%40b%20c", hn.reqs[0].URL.EscapedPath(), "escapes are sent as rendered, never doubled")
	assert.Empty(t, hn.body[0], "GET sends no body")
}

func TestAttioRequestRefusesAPathThatCouldLeaveTheAPI(t *testing.T) {
	for _, bad := range []string{"//evil.example.com/x", "/../../x", "/a%2F..%2Fb", "https://evil.example.com/v2/x", "/x#y", "/{{ params.x }}"} {
		hn := newHarness(t, 200, `{}`)
		_, err := hn.run("request", map[string]any{"method": "GET", "path": bad})
		require.Error(t, err, bad)
		assert.Empty(t, hn.reqs, bad)
	}
	hn := newHarness(t, 200, `{}`)
	_, err := hn.run("request", map[string]any{"method": "DELETE", "path": "/notes/n1"})
	require.Error(t, err, "DELETE is not offered")
	assert.Empty(t, hn.reqs)
}

func TestAttioSelfGet(t *testing.T) {
	hn := newHarness(t, 200, `{"active": true, "workspace_id": "w1", "workspace_name": "Acme", "workspace_slug": "acme", "scope": "note:read-write"}`)
	res, err := hn.run("self.get", map[string]any{})
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, "/v2/self", hn.reqs[0].URL.Path)
	assert.Equal(t, true, res.Data["active"])
	assert.Equal(t, "w1", res.Data["workspace_id"])

	hn = newHarness(t, 200, `{"active": false}`)
	res, err = hn.run("self.get", map[string]any{})
	require.NoError(t, err)
	assert.Equal(t, false, res.Data["active"], "a revoked token is inactive, not an error")
}

func TestAttioErrorsAreClassifiedAndNeverEchoTheToken(t *testing.T) {
	for name, tc := range map[string]struct {
		status    int
		body      string
		retryable bool
		contains  string
	}{
		"revoked":    {401, `{"status_code": 401, "type": "auth_error", "code": "unauthorized", "message": "bad token ` + attioToken + `"}`, false, "Reconnect Attio"},
		"scope":      {403, `{"status_code": 403, "message": "missing scope note:read-write"}`, false, "lacks a scope"},
		"not found":  {404, `{"message": "Record not found"}`, false, "not found"},
		"validation": {400, `{"status_code": 400, "type": "invalid_request_error", "message": "Invalid value"}`, false, "Invalid value"},
		"rate limit": {429, `{"status_code": 429, "type": "rate_limit_error", "message": "Rate limit exceeded"}`, true, "rate limit"},
		"server":     {503, `{}`, true, "retry"},
	} {
		t.Run(name, func(t *testing.T) {
			hn := newHarness(t, tc.status, tc.body)
			res, err := hn.run("request", map[string]any{"method": "POST", "path": "/notes", "body": map[string]any{"data": map[string]any{}}})
			require.NoError(t, err)
			require.True(t, res.IsError)
			assert.Equal(t, tc.retryable, res.Retryable)
			assert.Contains(t, res.Content, tc.contains)
			assert.NotContains(t, res.Content, attioToken)
		})
	}
}

// A 2xx that is not JSON fails the step, so the CRM sync acknowledges the
// row FAILED (an attempt), never DONE with no answer.
func TestAttioRequestRequiresAJSONResponse(t *testing.T) {
	hn := newHarness(t, 200, `<html>ok</html>`)
	res, err := hn.run("request", map[string]any{"method": "POST", "path": "/notes", "body": map[string]any{"data": map[string]any{}}})
	if err == nil {
		require.True(t, res.IsError, "a non-JSON 2xx is a failure")
	}
}
