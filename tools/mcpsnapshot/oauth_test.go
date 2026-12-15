// Copyright (c) 2025 Reliant Labs
package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/connections/mcpauth/mcpauthtest"
)

// browser is the developer's browser: it follows the authorization URL as a
// consenting user would and lands on the loopback callback.
func browser(t *testing.T, srv *mcpauthtest.Server) func(string) error {
	return func(authorizeURL string) error {
		back, err := srv.Consent(context.Background(), authorizeURL)
		if err != nil {
			t.Errorf("consent: %v", err)
			return err
		}
		return visit(t, back.String())
	}
}

// visit GETs a loopback URL, as the browser does.
func visit(t *testing.T, target string) error {
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Get(target) //nolint:noctx // a test's one GET to its own listener
	if err != nil {
		t.Errorf("callback: %v", err)
		return err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.Body.Close()
}

func writeManifest(t *testing.T, catalog, id, body string) {
	t.Helper()
	dir := filepath.Join(catalog, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func oauthOptions(srv *mcpauthtest.Server, open func(string) error) options {
	return options{
		timeout: 10 * time.Second,
		oauth:   true,
		hc:      srv.Client(),
		signIn:  signIn{openURL: open, out: io.Discard, timeout: 10 * time.Second},
	}
}

// -oauth with -id signs in the way the Connections broker does for an
// mcp_oauth manifest: discovery past Attio's decoy metadata to the pinned
// issuer, one dynamic registration of a public client for the loopback
// redirect, an authorization request with the manifest's scopes, its
// authorize_params, S256 and the RFC 8707 resource, and a token exchange
// carrying the same resource. The token then authorizes tools/list.
func TestOAuthSignsInWithTheManifestsMcpOAuthAndSnapshots(t *testing.T) {
	fake := &fakeServer{t: t}
	srv := mcpauthtest.NewAuthServer(t, mcpauthtest.Options{Decoy: true, RequireResource: true, MCPHandler: fake})
	catalog := t.TempDir()
	writeManifest(t, catalog, "acme", fmt.Sprintf(`id: acme
connection:
  base_url: %s
  auth:
    - mcp_oauth:
        authorization_server: %s
        scopes: [openid, offline_access, mcp]
        authorize_params: {prompt: consent}
mcp:
  url: %s
  include: ["*"]
  snapshot: {$ref: mcp_tools.yaml}
`, srv.MCP.URL, srv.Issuer, srv.MCPURL))

	o := oauthOptions(srv, browser(t, srv))
	o.id, o.catalog = "acme", catalog
	if err := run(o); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(filepath.Join(catalog, "acme", snapshotFile))
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Replace(wantSnapshot, "SOURCE", srv.MCPURL, 1); string(got) != want {
		t.Errorf("snapshot:\n%s\nwant:\n%s", got, want)
	}
	if got, want := strings.Join(fake.methods, ","), "initialize,notifications/initialized,tools/list,tools/list"; got != want {
		t.Errorf("methods = %s, want %s", got, want)
	}

	if n := srv.RegisterCalls(); n != 1 {
		t.Fatalf("register calls = %d, want 1", n)
	}
	reg := srv.Clients()[0]
	if reg.TokenAuthMethod != "none" || len(reg.RedirectURIs) != 1 || !strings.HasPrefix(reg.RedirectURIs[0], "http://127.0.0.1:") {
		t.Errorf("registered %+v, want a public client for a loopback redirect", reg)
	}
	if reg.Request["client_name"] != clientName {
		t.Errorf("client_name = %v", reg.Request["client_name"])
	}

	authz := srv.AuthorizeRequests()
	if len(authz) != 1 {
		t.Fatalf("authorize requests = %d, want 1", len(authz))
	}
	for k, want := range map[string]string{
		"client_id": reg.ClientID, "redirect_uri": reg.RedirectURIs[0], "scope": "openid offline_access mcp",
		"code_challenge_method": "S256", "resource": srv.MCPURL, "prompt": "consent", "response_type": "code",
	} {
		if got := authz[0].Get(k); got != want {
			t.Errorf("authorize %s = %q, want %q", k, got, want)
		}
	}
	tokens := srv.TokenRequests()
	if len(tokens) != 1 || tokens[0].Get("grant_type") != "authorization_code" || tokens[0].Get("resource") != srv.MCPURL || tokens[0].Get("client_secret") != "" {
		t.Errorf("token requests = %v, want one public authorization_code exchange for the resource", tokens)
	}
}

// Without a manifest, -oauth asks for the scopes the server's 401 names. A
// server that only takes confidential clients gets one, and the exchange
// authenticates with its secret.
func TestOAuthWithoutAManifestUsesTheScopeHintAndAConfidentialClient(t *testing.T) {
	srv := mcpauthtest.NewAuthServer(t, mcpauthtest.Options{
		TokenAuthMethods: []string{"client_secret_post"},
		Scopes:           []string{"mcp", "offline_access"},
		MCPHandler:       &fakeServer{t: t},
	})
	o := oauthOptions(srv, browser(t, srv))
	o.url, o.out = srv.MCPURL, filepath.Join(t.TempDir(), "tools.yaml")
	if err := run(o); err != nil {
		t.Fatal(err)
	}
	if got := srv.AuthorizeRequests()[0].Get("scope"); got != "mcp offline_access" {
		t.Errorf("scope = %q, want the 401's hint", got)
	}
	if got := srv.TokenRequests()[0].Get("client_secret"); got == "" || got != srv.Clients()[0].ClientSecret {
		t.Errorf("token request client_secret = %q, want the registered secret", got)
	}
	if _, err := os.Stat(o.out); err != nil {
		t.Error(err)
	}
}

// `resource: omit` is the escape hatch for a server that refuses RFC 8707.
func TestOAuthHonoursResourceOmit(t *testing.T) {
	srv := mcpauthtest.NewAuthServer(t, mcpauthtest.Options{RejectResource: true, MCPHandler: &fakeServer{t: t}})
	catalog := t.TempDir()
	writeManifest(t, catalog, "acme", fmt.Sprintf(`id: acme
connection:
  auth:
    - mcp_oauth: {authorization_server: %s, scopes: [mcp], resource: omit}
mcp: {url: %s}
`, srv.Issuer, srv.MCPURL))
	o := oauthOptions(srv, browser(t, srv))
	o.id, o.catalog = "acme", catalog
	if err := run(o); err != nil {
		t.Fatal(err)
	}
	if got := srv.AuthorizeRequests()[0]; got.Has("resource") {
		t.Errorf("authorize sent resource %q", got.Get("resource"))
	}
}

// A callback whose state is not this flow's is refused, and no code is
// exchanged.
func TestOAuthRefusesAForgedCallback(t *testing.T) {
	srv := mcpauthtest.NewAuthServer(t, mcpauthtest.Options{})
	forge := func(authorizeURL string) error {
		u, err := url.Parse(authorizeURL)
		if err != nil {
			return err
		}
		back, err := url.Parse(u.Query().Get("redirect_uri"))
		if err != nil {
			return err
		}
		back.RawQuery = url.Values{"state": {"not-the-flows"}, "code": {"stolen"}}.Encode()
		return visit(t, back.String())
	}
	o := oauthOptions(srv, forge)
	o.url, o.out = srv.MCPURL, filepath.Join(t.TempDir(), "tools.yaml")
	err := run(o)
	if err == nil || !strings.Contains(err.Error(), "state") {
		t.Fatalf("err = %v, want a state refusal", err)
	}
	if n := len(srv.TokenRequests()); n != 0 {
		t.Errorf("token requests = %d, want none", n)
	}
}

func TestOAuthAndTheBearerAreExclusive(t *testing.T) {
	o := options{url: "https://example.com/mcp", out: "-", timeout: time.Second, oauth: true, bearer: "tok"}
	if err := run(o); err == nil || !strings.Contains(err.Error(), bearerEnv) {
		t.Fatalf("err = %v, want a refusal naming %s", err, bearerEnv)
	}
}
