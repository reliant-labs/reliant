package oauthcallback

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

// With Hooks, the flow never opens a browser tab of its own: the authorize URL
// goes to Open (the caller redirects the browser there), and the callback
// sends the browser on to Finish's URL instead of rendering a page. This is the
// whole of the navigation transport's dependency on this package.
func TestRunWithHooks_OpenReceivesURLAndCallbackRedirectsToFinish(t *testing.T) {
	orig := openBrowser
	openBrowser = func(string) error {
		t.Error("openBrowser called although Hooks.Open was set")
		return nil
	}
	defer func() { openBrowser = orig }()

	cfg := codexShapedConfig(t)
	opened := make(chan string, 1)
	finishedWith := make(chan *Result, 1)
	hooks := Hooks{
		Open: func(u string) error { opened <- u; return nil },
		Finish: func(r *Result) string {
			finishedWith <- r
			return "https://app.example/return#code=" + r.Code
		},
	}

	type outcome struct {
		res *Result
		err error
	}
	done := make(chan outcome, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() {
		res, err := RunWithConfigHooks(ctx, codexAuthorizeTemplate, cfg, hooks)
		done <- outcome{res, err}
	}()

	var authorizeURL string
	select {
	case authorizeURL = <-opened:
	case <-ctx.Done():
		t.Fatal("Open was never called")
	}
	if !strings.Contains(authorizeURL, "redirect_uri=http%3A%2F%2Flocalhost%3A") {
		t.Fatalf("authorize URL %q has no filled-in redirect_uri", authorizeURL)
	}

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(baseURL(cfg) + "/auth/callback?code=c1&state=s1")
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("callback status = %d, want 303", resp.StatusCode)
	}
	if got := resp.Header.Get("Location"); got != "https://app.example/return#code=c1" {
		t.Fatalf("callback Location = %q, want Finish's URL", got)
	}
	if got := resp.Header.Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("Referrer-Policy = %q, want no-referrer: the callback URL carries the code", got)
	}

	o := <-done
	if o.err != nil {
		t.Fatalf("flow error: %v", o.err)
	}
	if o.res.Code != "c1" || o.res.State != "s1" {
		t.Fatalf("result = %+v", o.res)
	}
	if f := <-finishedWith; f.Code != "c1" || f.State != "s1" {
		t.Fatalf("Finish saw %+v", f)
	}
}

// An Open that fails ends the flow with its error, as a failed browser launch
// does.
func TestRunWithHooks_OpenErrorEndsFlow(t *testing.T) {
	cfg := codexShapedConfig(t)
	boom := errors.New("boom")
	_, err := RunWithConfigHooks(context.Background(), codexAuthorizeTemplate, cfg, Hooks{
		Open: func(string) error { return boom },
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want it to wrap the Open error", err)
	}
}
