// Copyright (c) 2025 Reliant Labs
package oauthhelper

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/auth/oauthcallback"
)

// # The navigation transport, for browsers that cannot fetch this helper
//
// POST /oauth/start is a fetch from the https web app to http://127.0.0.1.
// Chrome, Firefox and Edge treat loopback as potentially trustworthy, so that
// is not mixed content there. WebKit (Safari, and every iOS browser) blocks it
// as mixed content before any request leaves the browser: WebKit bug 171934
// is still open, and its MixedContentChecker exempts loopback only behind the
// Local Network Access preference, which is off. So in Safari the /health
// probe and /oauth/start both fail as an opaque network error, and this
// helper logs nothing, because nothing reached it.
//
// Mixed-content blocking applies to subresources, never to a top-level
// navigation, and every other leg of the flow already is one (the provider
// redirecting to the localhost callback works in Safari today). So the
// browser walks the whole flow itself:
//
//	app tab   ──opens──▶ http://127.0.0.1:19284/oauth/authorize?authorize_url_template=…&return_to=…
//	helper    ──303────▶ the provider's authorize URL (redirect_uri filled in)
//	provider  ──302────▶ http://localhost:<port>/callback?code=…&state=…
//	callback  ──303────▶ return_to#code=…&state=…&redirect_uri=…
//	return_to (the web app's own origin) hands the result to the tab that
//	          asked, which checks state and exchanges the code as before.
//
// A navigation carries no Origin, so it cannot be gated on one the way
// /oauth/start is. What protects it instead:
//
//   - return_to must be on an allowed origin and at ReturnPath, so the code
//     only ever lands on the static relay page of the reliant web app, never
//     on an attacker's page or an app route whose telemetry would record it.
//   - The authorize URL must be https on a known provider host, so this is
//     not an open redirect.
//   - Only a navigation starts a flow (Sec-Fetch-Mode, where the browser
//     sends it), so an <img> on some page cannot cancel a sign-in in flight.
//   - The page that started the flow holds the PKCE verifier and the state,
//     and drops any answer whose state it did not issue, so a flow some other
//     page started here yields a code nobody can use.

// ReturnPath is the web app's relay page, the only return_to path this helper
// redirects a code to (frontends/web/public/oauth-helper-return.html).
const ReturnPath = "/oauth-helper-return.html"

// navigableProviderHosts are the authorize hosts GET /oauth/authorize will
// redirect to: exact hosts, never a suffix match.
var navigableProviderHosts = map[string]bool{
	"claude.ai":           true, // Claude (frontends/web/src/lib/claude-oauth.ts)
	"auth.openai.com":     true, // Codex (codex-oauth.ts)
	"accounts.google.com": true, // Antigravity (antigravity-oauth.ts)
}

// authorizeRedirectBudget bounds how long the request waits for the flow to
// bind its callback port and produce the provider URL. Binding waits out a
// dying previous flow (oauthcallback's listenRetryBudget, 3s), so this leaves
// room for that and no more: past it the tab is told, rather than spinning.
var authorizeRedirectBudget = 10 * time.Second

func (s *Server) handleOAuthAuthorize(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// This URL carries the state and PKCE challenge; the provider has no use
	// for it as a Referer.
	w.Header().Set("Referrer-Policy", "no-referrer")

	// Only a navigation starts a flow here. A page that embeds this URL as an
	// image or fetches it would otherwise cancel the user's sign-in in flight
	// (a new attempt supersedes the old). Browsers that send Fetch Metadata
	// say which this is; one that sends none is let through, as a navigation
	// gains an attacker nothing anyway.
	if mode := r.Header.Get("Sec-Fetch-Mode"); mode != "" && mode != "navigate" {
		http.Error(w, "this endpoint is navigated to, not fetched", http.StatusForbidden)
		return
	}

	q := r.URL.Query()

	returnTo, refused := s.checkReturnTo(q.Get("return_to"))
	if refused != "" {
		// Nowhere safe to send the answer, so the tab is told here.
		writeNavigationPage(w, http.StatusBadRequest, "This sign-in link did not come from the Reliant web app",
			refused+" Start the sign-in again from Reliant.")
		return
	}

	template := q.Get("authorize_url_template")
	state := templateState(template)
	if err := checkAuthorizeTemplate(template); err != nil {
		redirectBack(w, r, returnTo, navigationError(state, "invalid_request", err.Error()))
		return
	}

	// As /oauth/start: this request is the first moment anything knows a
	// previous flow is unwanted (see cancelActiveFlow).
	s.cancelActiveFlow(errFlowSuperseded)

	flowCtx, cancelFlow := context.WithCancelCause(context.Background())
	flowID, releaseFlow := s.setActiveFlow(cancelFlow)
	provider := providerOf(template)
	started := time.Now()
	s.logger().InfoContext(r.Context(), "OAuth flow started", "flow", flowID, "provider", provider, "transport", "navigation")

	opened := make(chan string, 1)
	type finished struct {
		result *oauthcallback.Result
		err    error
	}
	done := make(chan finished, 1)
	hooks := oauthcallback.Hooks{
		Open: func(authorizeURL string) error {
			opened <- authorizeURL
			return nil
		},
		Finish: func(res *oauthcallback.Result) string {
			return returnURL(returnTo, navigationResult(res))
		},
	}

	// The flow outlives this request: the request ends with the redirect to
	// the provider, and the answer travels by the callback's redirect. It is
	// counted in flight so the daemon's idle timer cannot close the port
	// under a sign-in the user is still completing.
	s.mu.Lock()
	s.inFlight++
	s.mu.Unlock()
	go func() {
		defer func() {
			s.mu.Lock()
			s.inFlight--
			s.lastSeen = time.Now()
			s.mu.Unlock()
		}()
		result, err := s.runFlow(flowCtx, template, hooks)
		outcome := flowOutcome(err, context.Cause(flowCtx))
		releaseFlow()
		cancelFlow(nil)
		s.logFlowFinished(context.Background(), flowID, provider, outcome, time.Since(started), "transport", "navigation")
		done <- finished{result, err}
	}()

	select {
	case authorizeURL := <-opened:
		http.Redirect(w, r, authorizeURL, http.StatusSeeOther)
	case f := <-done:
		// Over before the browser went anywhere: the callback port could not
		// be had, or a sibling flow on the same fixed port answered for this
		// one (oauthcallback's reuse path), in which case its result is ours.
		if f.err != nil {
			redirectBack(w, r, returnTo, navigationError(state, "helper_error", f.err.Error()))
			return
		}
		redirectBack(w, r, returnTo, navigationResult(f.result))
	case <-time.After(authorizeRedirectBudget):
		cancelFlow(errFlowTimedOut)
		redirectBack(w, r, returnTo, navigationError(state, "helper_error",
			"The sign-in helper could not start the sign-in in time. Try again."))
	case <-r.Context().Done():
		// The tab went away before the provider URL was ready; nobody will
		// follow the flow, so stop it rather than hold the callback port.
		cancelFlow(context.Canceled)
	}
}

// errFlowTimedOut: a navigated flow never produced its provider URL.
var errFlowTimedOut = fmt.Errorf("%w: the provider URL was not ready in time", context.DeadlineExceeded)

// checkReturnTo admits only the relay page of an allowed origin. A refusal is
// a sentence for the tab, saying why.
func (s *Server) checkReturnTo(raw string) (*url.URL, string) {
	if raw == "" {
		return nil, "It has no return_to."
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
		return nil, "Its return_to is not an absolute web URL."
	}
	origin := u.Scheme + "://" + u.Host
	if !s.allowed[origin] {
		s.noteRejectedOrigin(origin)
		return nil, "This helper does not admit " + clip(origin, maxLoggedField) + "."
	}
	if u.Path != ReturnPath {
		return nil, "Its return_to is not the Reliant sign-in relay page."
	}
	u.RawQuery, u.Fragment, u.RawFragment = "", "", ""
	return u, ""
}

// checkAuthorizeTemplate admits only a known provider's https authorize URL
// that leaves the redirect_uri to this helper.
func checkAuthorizeTemplate(template string) error {
	if template == "" {
		return fmt.Errorf("authorize_url_template is required")
	}
	u, err := url.Parse(template)
	if err != nil || u.Scheme != "https" || u.User != nil || !navigableProviderHosts[strings.ToLower(u.Hostname())] || u.Port() != "" {
		return fmt.Errorf("authorize_url_template is not a supported provider's sign-in page")
	}
	if !strings.Contains(template, "{redirect_uri}") {
		return fmt.Errorf("authorize_url_template has no {redirect_uri} placeholder")
	}
	return nil
}

// templateState is the state the web app put in its authorize URL, echoed in
// an error so the waiting tab can tell the answer is for its flow.
func templateState(template string) string {
	u, err := url.Parse(template)
	if err != nil {
		return ""
	}
	return u.Query().Get("state")
}

// navigationResult is what the callback hands the web app: the same fields
// POST /oauth/start returns, plus the provider's error when there is no code.
func navigationResult(res *oauthcallback.Result) url.Values {
	v := url.Values{}
	if res == nil {
		v.Set("error", "helper_error")
		v.Set("error_description", "The sign-in finished without a result.")
		return v
	}
	v.Set("state", res.State)
	v.Set("redirect_uri", res.RedirectURI)
	if strings.TrimSpace(res.Code) != "" {
		v.Set("code", res.Code)
		return v
	}
	if res.OAuthError != "" {
		v.Set("error", res.OAuthError)
	} else {
		v.Set("error", "invalid_callback")
	}
	if res.OAuthErrorDescription != "" {
		v.Set("error_description", res.OAuthErrorDescription)
	}
	return v
}

func navigationError(state, code, description string) url.Values {
	v := url.Values{}
	if state != "" {
		v.Set("state", state)
	}
	v.Set("error", code)
	v.Set("error_description", description)
	return v
}

// redirectBack sends the tab to return_to with v. return_to is not taint
// here: checkReturnTo admitted only the relay page of an allowed origin.
func redirectBack(w http.ResponseWriter, r *http.Request, returnTo *url.URL, v url.Values) {
	http.Redirect(w, r, returnURL(returnTo, v), http.StatusSeeOther) //nolint:gosec // G710: return_to passed checkReturnTo's origin allowlist and fixed path
}

// returnURL puts v in return_to's FRAGMENT: a fragment is never sent to a
// server or in a Referer, so the code reaches only the page's own script.
func returnURL(returnTo *url.URL, v url.Values) string {
	u := *returnTo
	u.Fragment = ""
	u.RawFragment = ""
	return u.String() + "#" + v.Encode()
}

// writeNavigationPage is what the tab shows when there is nowhere safe to
// send it.
func writeNavigationPage(w http.ResponseWriter, status int, title, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<!DOCTYPE html><html><body style="font-family:system-ui;display:flex;justify-content:center;align-items:center;height:100vh;margin:0;background:#1a1a2e;color:#e0e0e0"><div style="text-align:center;max-width:32rem"><h2>%s</h2><p>%s</p></div></body></html>`,
		html.EscapeString(title), html.EscapeString(body))
}
