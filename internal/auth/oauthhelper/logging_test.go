// Copyright (c) 2025 Reliant Labs
package oauthhelper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/auth/oauthcallback"
)

// syncBuffer is a bytes.Buffer safe for the helper's goroutines to write while
// the test reads.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// lines decodes every JSON log line written so far.
func (b *syncBuffer) lines(t *testing.T) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(b.String()), "\n") {
		if l == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("log line is not JSON: %q: %v", l, err)
		}
		out = append(out, m)
	}
	return out
}

func (b *syncBuffer) find(t *testing.T, msg string, match func(map[string]any) bool) map[string]any {
	t.Helper()
	for _, l := range b.lines(t) {
		if l["msg"] == msg && (match == nil || match(l)) {
			return l
		}
	}
	t.Fatalf("no %q line matched; got:\n%s", msg, b.String())
	return nil
}

func startLoggedServer(t *testing.T, flow flowRunner) (*Server, *syncBuffer) {
	t.Helper()
	logs := &syncBuffer{}
	srv, err := Start(Options{
		Port:    freePort(t),
		Source:  "auth-serve",
		Logger:  slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelInfo})),
		runFlow: flow,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	return srv, logs
}

// The startup line names the version and the origins, so a pasted terminal
// answers "is this helper too old, and will it admit my page?" on its own.
func TestLog_StartupNamesVersionAndOrigins(t *testing.T) {
	_, logs := startLoggedServer(t, nil)

	line := logs.find(t, "OAuth helper listening", nil)
	if line["version"] == "" || line["version"] == nil {
		t.Errorf("startup line has no version: %v", line)
	}
	if line["source"] != "auth-serve" {
		t.Errorf("source = %v, want auth-serve", line["source"])
	}
	origins, _ := line["allowed_origins"].([]any)
	found := false
	for _, o := range origins {
		if o == "https://app.reliantlabs.io" {
			found = true
		}
	}
	if !found {
		t.Errorf("allowed_origins %v does not name https://app.reliantlabs.io", origins)
	}
}

// Every request is one line carrying what a support conversation needs:
// method, path, origin, whether it was admitted, whether it was Chrome's
// Private Network preflight and whether that was answered, status, duration.
func TestLog_RequestLineFields(t *testing.T) {
	srv, logs := startLoggedServer(t, nil)

	// Chrome's preflight from the hosted app.
	req, _ := http.NewRequest(http.MethodOptions, "http://"+srv.Addr()+"/health", nil)
	req.Header.Set("Origin", "https://app.reliantlabs.io")
	req.Header.Set("Access-Control-Request-Method", http.MethodGet)
	req.Header.Set("Access-Control-Request-Private-Network", "true")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("OPTIONS: %v", err)
	}
	resp.Body.Close()

	// A probe from a page this helper does not admit.
	req, _ = http.NewRequest(http.MethodGet, "http://"+srv.Addr()+"/health", nil)
	req.Header.Set("Origin", "https://evil.example.com")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	resp.Body.Close()

	pre := logs.find(t, "OAuth helper request", func(l map[string]any) bool { return l["method"] == "OPTIONS" })
	for k, want := range map[string]any{
		"path":                      "/health",
		"origin":                    "https://app.reliantlabs.io",
		"origin_allowed":            true,
		"private_network_preflight": true,
		"private_network_answered":  true,
		"status":                    float64(http.StatusNoContent),
	} {
		if pre[k] != want {
			t.Errorf("preflight line %s = %v, want %v", k, pre[k], want)
		}
	}
	if _, ok := pre["duration_ms"]; !ok {
		t.Error("preflight line has no duration_ms")
	}

	get := logs.find(t, "OAuth helper request", func(l map[string]any) bool { return l["method"] == "GET" })
	for k, want := range map[string]any{
		"origin":                    "https://evil.example.com",
		"origin_allowed":            false,
		"private_network_preflight": false,
		"private_network_answered":  false,
		"status":                    float64(http.StatusOK),
	} {
		if get[k] != want {
			t.Errorf("refused-origin line %s = %v, want %v", k, get[k], want)
		}
	}
}

// A flow logs its start and finish with provider and outcome, and NEVER the
// authorization code, the state, or the authorize URL (which carries the PKCE
// challenge): those are what this helper exists to carry, and a terminal is
// pasted into bug reports.
func TestLog_FlowLinesCarryNoSecrets(t *testing.T) {
	const (
		code      = "SECRET-AUTH-CODE-9f8e7d"
		state     = "SECRET-STATE-1a2b3c"
		challenge = "SECRET-PKCE-CHALLENGE-4d5e6f"
	)
	flow := func(context.Context, string, oauthcallback.Hooks) (*oauthcallback.Result, error) {
		return &oauthcallback.Result{Code: code, State: state, RedirectURI: "http://localhost:1455/auth/callback"}, nil
	}
	srv, logs := startLoggedServer(t, flow)

	tmpl := "https://auth.openai.com/oauth/authorize?code_challenge=" + challenge + "&state=" + state + "&redirect_uri={redirect_uri}"
	if err := postOAuthStart(context.Background(), srv.Addr(), tmpl); err != nil {
		t.Fatalf("POST /oauth/start: %v", err)
	}

	started := logs.find(t, "OAuth flow started", nil)
	if started["provider"] != "codex" {
		t.Errorf("started provider = %v, want codex", started["provider"])
	}
	finished := logs.find(t, "OAuth flow finished", nil)
	if finished["provider"] != "codex" || finished["outcome"] != "ok" {
		t.Errorf("finished = %v, want provider=codex outcome=ok", finished)
	}
	if finished["flow"] != started["flow"] {
		t.Errorf("finish flow id %v != start flow id %v", finished["flow"], started["flow"])
	}
	logs.find(t, "OAuth helper request", func(l map[string]any) bool {
		return l["path"] == "/oauth/start" && l["status"] == float64(http.StatusOK)
	})

	all := logs.String()
	for _, secret := range []string{code, state, challenge, "code_challenge", "authorize?"} {
		if strings.Contains(all, secret) {
			t.Errorf("logs contain %q:\n%s", secret, all)
		}
	}
}

// Provider callback errors are untrusted, including their error descriptions.
// Exercise the foreground helper's text handler as well as structured logging.
func TestLog_FailedFlowCarriesNoSecrets(t *testing.T) {
	const secret = "SECRET-CALLBACK-CREDENTIAL-9f8e7d"
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			logs := &syncBuffer{}
			var handler slog.Handler = slog.NewTextHandler(logs, nil)
			if format == "json" {
				handler = slog.NewJSONHandler(logs, nil)
			}
			srv, err := Start(Options{
				Port: freePort(t), Source: "auth-serve", Logger: slog.New(handler),
				runFlow: func(context.Context, string, oauthcallback.Hooks) (*oauthcallback.Result, error) {
					return nil, errors.New("OAuth authorization failed: " + secret + ": provider details " + secret)
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = srv.Shutdown(ctx)
			})
			if err := postOAuthStart(context.Background(), srv.Addr(), "https://auth.openai.com/oauth/authorize?state="+secret+"&redirect_uri={redirect_uri}"); err != nil {
				t.Fatalf("POST /oauth/start: %v", err)
			}
			all := logs.String()
			for _, forbidden := range []string{secret, "provider details", "OAuth authorization failed", "authorize?"} {
				if strings.Contains(all, forbidden) {
					t.Errorf("logs contain %q:\n%s", forbidden, all)
				}
			}
			if format == "json" {
				line := logs.find(t, "OAuth flow finished", nil)
				if line["outcome"] != flowError || line["level"] != "WARN" || line["provider"] != "codex" {
					t.Errorf("unexpected failure diagnostic: %v", line)
				}
			} else if !strings.Contains(all, "outcome=error") || !strings.Contains(all, "level=WARN") {
				t.Errorf("missing bounded failure diagnostic: %s", all)
			}
		})
	}
}

// A flow the next attempt cancels says so, rather than reading as a failure.
func TestLog_SupersededFlowOutcome(t *testing.T) {
	flow := func(ctx context.Context, _ string, _ oauthcallback.Hooks) (*oauthcallback.Result, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	srv, logs := startLoggedServer(t, flow)
	tmpl := "https://claude.ai/oauth/authorize?redirect_uri={redirect_uri}"

	firstCtx, cancelFirst := context.WithCancel(context.Background())
	defer cancelFirst()
	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		_ = postOAuthStart(firstCtx, srv.Addr(), tmpl)
	}()
	waitFor(t, func() bool { return strings.Contains(logs.String(), "OAuth flow started") })

	secondCtx, cancelSecond := context.WithCancel(context.Background())
	defer cancelSecond()
	go func() { _ = postOAuthStart(secondCtx, srv.Addr(), tmpl) }()

	waitFor(t, func() bool { return strings.Contains(logs.String(), `"outcome":"superseded"`) })
	line := logs.find(t, "OAuth flow finished", func(l map[string]any) bool { return l["outcome"] == "superseded" })
	if line["provider"] != "claude" || line["level"] != "INFO" {
		t.Errorf("superseded line = %v, want provider=claude at INFO", line)
	}
	cancelFirst()
	<-firstDone
}

func TestLog_ShutdownCancelsFlow(t *testing.T) {
	started := make(chan struct{})
	cancelled := make(chan struct{})
	srv, logs := startLoggedServer(t, func(ctx context.Context, _ string, _ oauthcallback.Hooks) (*oauthcallback.Result, error) {
		close(started)
		<-ctx.Done()
		close(cancelled)
		return nil, ctx.Err()
	})
	done := make(chan error, 1)
	go func() {
		done <- postOAuthStart(context.Background(), srv.Addr(), "https://claude.ai/oauth/authorize?redirect_uri={redirect_uri}")
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("flow did not start")
	}
	if err := srv.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	select {
	case <-cancelled:
	default:
		t.Fatal("shutdown did not cancel the active flow")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("POST /oauth/start: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("cancelled request did not finish")
	}
	line := logs.find(t, "OAuth flow finished", nil)
	if line["outcome"] != flowShutdown || line["level"] != "INFO" {
		t.Errorf("shutdown line = %v, want shutdown at INFO (not superseded)", line)
	}
}

func TestFlowOutcome(t *testing.T) {
	for _, tc := range []struct {
		err, cause error
		want       string
	}{
		{nil, nil, flowOK},
		{context.Canceled, errFlowSuperseded, flowSuperseded},
		{context.Canceled, errHelperShutdown, flowShutdown},
		{context.DeadlineExceeded, context.DeadlineExceeded, flowTimeout},
		{context.Canceled, context.Canceled, flowCancelled},
		{errors.New("OAuth authorization failed: access_denied"), nil, flowError},
	} {
		if got := flowOutcome(tc.err, tc.cause); got != tc.want {
			t.Errorf("flowOutcome(%v, %v) = %q, want %q", tc.err, tc.cause, got, tc.want)
		}
	}
}

func TestProviderOf(t *testing.T) {
	for in, want := range map[string]string{
		"https://claude.ai/oauth/authorize?x=1":                  "claude",
		"https://auth.openai.com/oauth/authorize?redirect_uri=1": "codex",
		"https://accounts.google.com/o/oauth2/auth?x=1":          "antigravity",
		"https://example.com/authorize?host=claude.ai":           "other",
		"not a url": "other",
	} {
		if got := providerOf(in); got != want {
			t.Errorf("providerOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition never held")
}
