// Copyright (c) 2025 Reliant Labs

// Package linkedin_test pins the embedded `linkedin` manifest: its scopes,
// that post.create is never an agent tool, and the request post.create sends
// and how it classifies LinkedIn's answers, through the real declarative
// runner against an httptest fake of api.linkedin.com.
//
// The request shape is LinkedIn's Posts API text-only sample
// (learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/posts-api,
// fetched 2026-12-09): POST /rest/posts with Linkedin-Version and
// X-Restli-Protocol-Version: 2.0.0, answered 201 with the post URN in the
// x-restli-id header.
package linkedin_test

import (
	"context"
	"crypto/x509"
	"encoding/json"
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
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
)

const token = "AQV-fake-linkedin-token-77"

func shipped(t *testing.T) *reliantv1.IntegrationManifest {
	t.Helper()
	for _, m := range catalog.MustBuiltin().Manifests() {
		if m.GetId() == "linkedin" {
			return m
		}
	}
	t.Fatal("the built-in catalog has no linkedin manifest")
	return nil
}

func TestScopesAreExactlyPostingAndIdentity(t *testing.T) {
	auth := shipped(t).GetConnection().GetAuth()
	require.Len(t, auth, 1, "OAuth only: a personal profile is posted to with the member's own grant")
	o := auth[0].GetOauth2()
	require.NotNil(t, o)
	assert.Equal(t, []string{"openid", "profile", "w_member_social"}, o.GetScopes(), "email is deliberately not requested")
	assert.Equal(t, "https://www.linkedin.com/oauth/v2/authorization", o.GetAuthorizeUrl())
	assert.Equal(t, "https://www.linkedin.com/oauth/v2/accessToken", o.GetTokenUrl())
	for _, s := range o.GetScopes() {
		assert.NotContains(t, s, "organization", "company-page posting is a separate, vetted product")
	}
}

func TestProbeRecordsTheAuthorURN(t *testing.T) {
	c := shipped(t).GetConnection()
	assert.Equal(t, "/v2/userinfo", c.GetProbe().GetPath())
	assert.Equal(t, "'urn:li:person:' + response.sub", c.GetProbe().GetExternalId())
	h := c.GetDefaultHeaders()
	assert.Regexp(t, `^20\d{4}$`, h["Linkedin-Version"], "LinkedIn-Version is YYYYMM")
	assert.Equal(t, "2.0.0", h["X-Restli-Protocol-Version"])
}

// LinkedIn API Terms §3.1 and the rule that a person approves every outward
// action: post.create is reachable only through GTM's press-to-publish path,
// never as a tool an agent could call or a person could auto-approve.
func TestPostCreateIsNeverAnAgentTool(t *testing.T) {
	var found bool
	for _, a := range shipped(t).GetActions() {
		assert.False(t, a.GetTool().GetExpose(), "%s: no LinkedIn action is an agent tool", a.GetId())
		if a.GetId() == "post.create" {
			found = true
			assert.True(t, a.GetMutates())
			assert.Equal(t, "server", a.GetPlacement())
		}
	}
	require.True(t, found)
}

type recorded struct {
	Method string
	Path   string
	Header http.Header
	Body   map[string]any
}

type fake struct {
	t     *testing.T
	srv   *httptest.Server
	mu    sync.Mutex
	got   []recorded
	reply http.HandlerFunc
}

func newFake(t *testing.T, reply http.HandlerFunc) *fake {
	t.Helper()
	f := &fake{t: t, reply: reply}
	f.srv = netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		rec := recorded{Method: r.Method, Path: r.URL.EscapedPath(), Header: r.Header.Clone()}
		if len(raw) > 0 {
			require.NoError(t, json.Unmarshal(raw, &rec.Body), "request body must be JSON: %s", raw)
		}
		f.mu.Lock()
		f.got = append(f.got, rec)
		f.mu.Unlock()
		f.reply(w, r)
	}))
	return f
}

func (f *fake) only() recorded {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	require.Len(f.t, f.got, 1, "exactly one request: a post is never retried")
	return f.got[0]
}

type staticCred struct{}

func (staticCred) ConnectionID() string      { return "conn_linkedin" }
func (staticCred) Params() map[string]string { return nil }
func (staticCred) Scrub(s string) string     { return strings.ReplaceAll(s, token, "[redacted]") }
func (staticCred) Apply(r *http.Request) error {
	r.Header.Set("Authorization", "Bearer "+token)
	return nil
}

type staticSource struct{}

func (staticSource) Credential(context.Context, httpaction.CredentialRequest) (httpaction.Credential, error) {
	return staticCred{}, nil
}

func (f *fake) post(params map[string]any) *httpaction.Result {
	f.t.Helper()
	resolved, err := catalog.MustBuiltin().Resolve("linkedin/post.create@1")
	require.NoError(f.t, err)
	m := proto.Clone(resolved.Manifest).(*reliantv1.IntegrationManifest)
	m.Connection.BaseUrl = f.srv.URL
	var action *reliantv1.ActionSpec
	for _, a := range m.GetActions() {
		if a.GetId() == "post.create" {
			action = a
		}
	}
	pool := x509.NewCertPool()
	pool.AddCert(f.srv.Certificate())
	runner := httpaction.NewRunner(netguardtest.Guard()).WithRootCAs(pool)
	res, err := runner.RunAuthenticated(context.Background(), m, action, params, staticSource{}, httpaction.CallSite{RunID: "run-1", NodeID: "n"})
	require.NoError(f.t, err)
	return res
}

func created(urn string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if urn != "" {
			w.Header().Set("x-restli-id", urn)
		}
		w.WriteHeader(http.StatusCreated)
	}
}

func TestPostCreateSendsThePostsAPIRequest(t *testing.T) {
	f := newFake(t, created("urn:li:share:6844785523593134080"))
	res := f.post(map[string]any{"author": "urn:li:person:782bbtaQ", "commentary": "Hello from Reliant"})
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, map[string]any{
		"id":  "urn:li:share:6844785523593134080",
		"url": "https://www.linkedin.com/feed/update/urn:li:share:6844785523593134080/",
	}, res.Data)

	req := f.only()
	assert.Equal(t, "POST", req.Method)
	assert.Equal(t, "/rest/posts", req.Path)
	assert.Equal(t, "Bearer "+token, req.Header.Get("Authorization"))
	assert.Equal(t, "202611", req.Header.Get("Linkedin-Version"))
	assert.Equal(t, "2.0.0", req.Header.Get("X-Restli-Protocol-Version"))
	assert.Equal(t, "application/json", req.Header.Get("Content-Type"))
	assert.Equal(t, map[string]any{
		"author":     "urn:li:person:782bbtaQ",
		"commentary": "Hello from Reliant",
		"visibility": "PUBLIC",
		"distribution": map[string]any{
			"feedDistribution":               "MAIN_FEED",
			"targetEntities":                 []any{},
			"thirdPartyDistributionChannels": []any{},
		},
		"lifecycleState":            "PUBLISHED",
		"isReshareDisabledByAuthor": false,
	}, req.Body)
}

func TestPostCreateVisibilityConnections(t *testing.T) {
	f := newFake(t, created("urn:li:ugcPost:68447855235931240"))
	res := f.post(map[string]any{"author": "urn:li:person:782bbtaQ", "commentary": "x", "visibility": "CONNECTIONS"})
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, "CONNECTIONS", f.only().Body["visibility"])
}

// Every failure a post can meet is classified once: none is retryable, since
// a retry of a post is an unattended post (and LinkedIn has no idempotency
// key), and a 2xx without the post's URN is an error, not a success.
func TestPostCreateFailures(t *testing.T) {
	cases := []struct {
		name   string
		reply  http.HandlerFunc
		status int
		says   string
	}{
		{"created without id", created(""), 201, "whether the post was published is unknown"},
		{"expired or revoked", status(401, `{"status":401,"serviceErrorCode":65601,"code":"REVOKED_ACCESS_TOKEN","message":"The token used in the request has been revoked by the user"}`), 401, "reconnect LinkedIn"},
		{"no permission", status(403, `{"status":403,"serviceErrorCode":100,"code":"ACCESS_DENIED","message":"Not enough permissions to access: partnerApiPostsExternal.CREATE.20261101"}`), 403, "refused permission"},
		{"daily limit", status(429, `{"status":429,"message":"Resource level throttle APPLICATION DAY limit for calls to this resource is reached."}`), 429, "daily limit"},
		{"too long", status(422, `{"status":422,"code":"FIELD_LENGTH_TOO_LONG","message":"/commentary: length 3200 exceeds 3000"}`), 422, "/commentary: length 3200 exceeds 3000"},
		{"bad request", status(400, `{"status":400,"message":"Invalid author"}`), 400, "Invalid author"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t, tc.reply)
			res := f.post(map[string]any{"author": "urn:li:person:782bbtaQ", "commentary": "x"})
			require.True(t, res.IsError)
			assert.False(t, res.Retryable, "a post is never retried")
			assert.Equal(t, tc.status, res.StatusCode)
			assert.Contains(t, res.Content, tc.says)
			assert.NotContains(t, res.Content, token)
			f.only()
		})
	}
}

func status(code int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}
}
