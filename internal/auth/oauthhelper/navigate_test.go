// Copyright (c) 2025 Reliant Labs
package oauthhelper

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/auth/oauthcallback"
)

const (
	navReturnTo = "https://app.reliantlabs.io" + ReturnPath
	navTemplate = "https://claude.ai/oauth/authorize?client_id=x&redirect_uri={redirect_uri}&state=s1"
)

// noFollow is the browser seen one hop at a time.
var noFollow = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Timeout:       10 * time.Second,
}

func startNavServer(t *testing.T, flow flowRunner) *Server {
	t.Helper()
	srv, err := Start(Options{Port: freePort(t), Source: "auth-serve", runFlow: flow})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	return srv
}

// realFlowOnFreePort is the production flow (oauthcallback) with Claude's
// callback shape on a port of the OS's choosing.
func realFlowOnFreePort(ctx context.Context, template string, hooks oauthcallback.Hooks) (*oauthcallback.Result, error) {
	return oauthcallback.RunWithConfigHooks(ctx, template, oauthcallback.CallbackConfig{
		ListenHost:   "127.0.0.1",
		RedirectHost: "127.0.0.1",
		CallbackPath: "/callback",
	}, hooks)
}

func authorizeURL(helperAddr, template, returnTo string) string {
	q := url.Values{}
	q.Set("authorize_url_template", template)
	q.Set("return_to", returnTo)
	return "http://" + helperAddr + "/oauth/authorize?" + q.Encode()
}

func getNoFollow(t *testing.T, u string) *http.Response {
	t.Helper()
	resp, err := noFollow.Get(u)
	if err != nil {
		t.Fatalf("GET %s: %v", u, err)
	}
	resp.Body.Close()
	return resp
}

// fragmentOf parses the result the helper put in return_to's fragment,
// checking it is return_to it was sent to.
func fragmentOf(t *testing.T, location string) url.Values {
	t.Helper()
	base, frag, ok := strings.Cut(location, "#")
	if !ok || base != navReturnTo {
		t.Fatalf("Location = %q, want %s#…", location, navReturnTo)
	}
	v, err := url.ParseQuery(frag)
	if err != nil {
		t.Fatalf("fragment %q: %v", frag, err)
	}
	return v
}

// THE SAFARI PATH, end to end. Safari refuses the web app's fetch to this
// helper as mixed content, so the browser walks the flow as navigations: to
// the helper, on to the provider, back to the localhost callback, and on to
// the web app's relay page with the code in the fragment. Every hop here is a
// redirect a browser follows, never a response a page script has to read.
func TestNavigation_WalksTheWholeFlowAsRedirects(t *testing.T) {
	srv := startNavServer(t, realFlowOnFreePort)

	// Hop 1: the helper sends the tab to the provider.
	resp := getNoFollow(t, authorizeURL(srv.Addr(), navTemplate, navReturnTo))
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303 to the provider", resp.StatusCode)
	}
	provider, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || provider.Host != "claude.ai" || provider.Path != "/oauth/authorize" {
		t.Fatalf("Location = %q, want the Claude authorize URL", resp.Header.Get("Location"))
	}
	if got := provider.Query().Get("state"); got != "s1" {
		t.Errorf("provider state = %q, want the web app's s1", got)
	}
	redirectURI := provider.Query().Get("redirect_uri")
	if !strings.HasPrefix(redirectURI, "http://127.0.0.1:") || !strings.HasSuffix(redirectURI, "/callback") {
		t.Fatalf("redirect_uri = %q, want the bound localhost callback", redirectURI)
	}
	if got := resp.Header.Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("Referrer-Policy = %q, want no-referrer", got)
	}

	// Hop 2: the provider redirects back; the callback sends the tab to the
	// web app's relay page with the result.
	resp = getNoFollow(t, redirectURI+"?code=the-code&state=s1")
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("callback status = %d, want 303 to return_to", resp.StatusCode)
	}
	got := fragmentOf(t, resp.Header.Get("Location"))
	if got.Get("code") != "the-code" || got.Get("state") != "s1" || got.Get("redirect_uri") != redirectURI {
		t.Fatalf("fragment = %v, want code, state and the redirect_uri the exchange needs", got)
	}
}

// The provider refusing (the user clicked Deny) still comes back to the web
// app, as an error it can show, rather than stranding the tab on localhost.
func TestNavigation_ProviderErrorReturnsToTheApp(t *testing.T) {
	srv := startNavServer(t, realFlowOnFreePort)

	resp := getNoFollow(t, authorizeURL(srv.Addr(), navTemplate, navReturnTo))
	provider, _ := url.Parse(resp.Header.Get("Location"))
	redirectURI := provider.Query().Get("redirect_uri")

	resp = getNoFollow(t, redirectURI+"?error=access_denied&error_description=nope&state=s1")
	got := fragmentOf(t, resp.Header.Get("Location"))
	if got.Get("error") != "access_denied" || got.Get("error_description") != "nope" || got.Get("state") != "s1" || got.Has("code") {
		t.Fatalf("fragment = %v, want the provider's error and the state", got)
	}
}

// return_to decides where an authorization code goes, and a navigation
// carries no Origin to check, so return_to is held to the allowed origins and
// the one relay page. Anything else is refused on the helper's own page and
// no flow starts.
func TestNavigation_RefusesReturnToOffTheRelayPage(t *testing.T) {
	started := make(chan struct{}, 4)
	srv := startNavServer(t, func(ctx context.Context, _ string, _ oauthcallback.Hooks) (*oauthcallback.Result, error) {
		started <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	})

	for _, returnTo := range []string{
		"",
		"https://evil.example" + ReturnPath,
		"https://app.reliantlabs.io.evil.example" + ReturnPath,
		"https://app.reliantlabs.io/settings",
		"https://user@app.reliantlabs.io" + ReturnPath,
		"javascript:alert(1)",
	} {
		resp := getNoFollow(t, authorizeURL(srv.Addr(), navTemplate, returnTo))
		if resp.StatusCode != http.StatusBadRequest || resp.Header.Get("Location") != "" {
			t.Errorf("return_to %q: status %d Location %q, want a 400 page and no redirect",
				returnTo, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	select {
	case <-started:
		t.Fatal("a flow started for a refused return_to")
	default:
	}
}

// The authorize URL must be a known provider's, or this helper is an open
// redirect any page can bounce a user through. The refusal goes back to the
// web app with the state, so the waiting tab shows it.
func TestNavigation_RefusesUnknownProvider(t *testing.T) {
	srv := startNavServer(t, func(context.Context, string, oauthcallback.Hooks) (*oauthcallback.Result, error) {
		t.Error("a flow started for an unknown provider")
		return nil, errors.New("unreachable")
	})

	for _, template := range []string{
		"https://evil.example/authorize?redirect_uri={redirect_uri}&state=s1",
		"https://claude.ai.evil.example/authorize?redirect_uri={redirect_uri}&state=s1",
		"http://claude.ai/oauth/authorize?redirect_uri={redirect_uri}&state=s1",
		"https://claude.ai:8443/oauth/authorize?redirect_uri={redirect_uri}&state=s1",
		"https://claude.ai/oauth/authorize?redirect_uri=https://evil.example&state=s1",
	} {
		resp := getNoFollow(t, authorizeURL(srv.Addr(), template, navReturnTo))
		if resp.StatusCode != http.StatusSeeOther {
			t.Errorf("template %q: status %d, want 303 back to the app", template, resp.StatusCode)
			continue
		}
		got := fragmentOf(t, resp.Header.Get("Location"))
		if got.Get("error") != "invalid_request" || got.Get("state") != "s1" {
			t.Errorf("template %q: fragment %v, want invalid_request with the state", template, got)
		}
	}
}

// A flow that cannot start (the callback port is unavailable) reports back to
// the web app instead of leaving the tab on a blank localhost page.
func TestNavigation_FlowFailureBeforeProviderReturnsToTheApp(t *testing.T) {
	srv := startNavServer(t, func(context.Context, string, oauthcallback.Hooks) (*oauthcallback.Result, error) {
		return nil, errors.New("failed to start callback listener: address already in use")
	})

	resp := getNoFollow(t, authorizeURL(srv.Addr(), navTemplate, navReturnTo))
	got := fragmentOf(t, resp.Header.Get("Location"))
	if got.Get("error") != "helper_error" || got.Get("state") != "s1" ||
		!strings.Contains(got.Get("error_description"), "address already in use") {
		t.Fatalf("fragment = %v, want helper_error naming the cause", got)
	}
}

// As with POST /oauth/start, a new attempt cancels the previous flow, which
// would otherwise hold the provider's fixed callback port (Codex's 1455)
// forever once its tab was closed.
func TestNavigation_NewAttemptCancelsThePreviousFlow(t *testing.T) {
	firstCancelled := make(chan struct{})
	var calls atomic.Int32
	srv := startNavServer(t, func(ctx context.Context, _ string, hooks oauthcallback.Hooks) (*oauthcallback.Result, error) {
		first := calls.Add(1) == 1
		if err := hooks.Open("https://claude.ai/oauth/authorize?state=s1"); err != nil {
			return nil, err
		}
		<-ctx.Done()
		if first {
			close(firstCancelled)
		}
		return nil, ctx.Err()
	})

	getNoFollow(t, authorizeURL(srv.Addr(), navTemplate, navReturnTo))
	getNoFollow(t, authorizeURL(srv.Addr(), navTemplate, navReturnTo))
	select {
	case <-firstCancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("the second attempt did not cancel the first flow")
	}
}

// The navigated flow outlives its request, so it must hold the daemon's idle
// timer off until the user finishes in the provider's tab.
func TestNavigation_FlowCountsAsInFlight(t *testing.T) {
	release := make(chan struct{})
	srv := startNavServer(t, func(ctx context.Context, _ string, hooks oauthcallback.Hooks) (*oauthcallback.Result, error) {
		_ = hooks.Open("https://claude.ai/oauth/authorize?state=s1")
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil, errors.New("done")
	})

	getNoFollow(t, authorizeURL(srv.Addr(), navTemplate, navReturnTo))
	// The request leaves in flight a moment after its response. The flow,
	// counted before the redirect was written and blocked until release, is
	// what remains.
	inFlight := func() int {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		return srv.inFlight
	}
	waitFor(t, func() bool { return inFlight() == 1 })
	close(release)
	waitFor(t, func() bool { return inFlight() == 0 })
}

// ReturnPath is a contract with the web app: the helper only redirects a code
// there, and a page must exist there to relay it. The file is the web app's
// static relay page, served from its public directory.
func TestNavigation_ReturnPathIsTheWebAppRelayPage(t *testing.T) {
	page, err := os.ReadFile(filepath.Join("..", "..", "..", "frontends", "web", "public", ReturnPath))
	if err != nil {
		t.Fatalf("the relay page the helper redirects to is missing: %v", err)
	}
	if !strings.Contains(string(page), "oauth-helper-return.js") {
		t.Errorf("%s does not load its relay script", ReturnPath)
	}
}

// A sub-resource request (an <img> on any page, a fetch) must not start a
// flow: starting one cancels the sign-in the user has in flight.
func TestNavigation_RefusesNonNavigationRequests(t *testing.T) {
	srv := startNavServer(t, func(context.Context, string, oauthcallback.Hooks) (*oauthcallback.Result, error) {
		t.Error("a flow started for a non-navigation request")
		return nil, errors.New("unreachable")
	})

	for _, mode := range []string{"no-cors", "cors", "same-origin"} {
		req, _ := http.NewRequest(http.MethodGet, authorizeURL(srv.Addr(), navTemplate, navReturnTo), nil)
		req.Header.Set("Sec-Fetch-Mode", mode)
		resp, err := noFollow.Do(req)
		if err != nil {
			t.Fatalf("GET: %v", err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("Sec-Fetch-Mode %s: status %d, want 403", mode, resp.StatusCode)
		}
	}

	// What Safari sends for the sign-in tab is let through.
	req, _ := http.NewRequest(http.MethodGet, authorizeURL(srv.Addr(), "https://evil.example/?redirect_uri={redirect_uri}&state=s1", navReturnTo), nil)
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	resp, err := noFollow.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Errorf("Sec-Fetch-Mode navigate: status %d, want 303", resp.StatusCode)
	}
}
