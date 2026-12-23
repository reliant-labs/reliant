// Copyright (c) 2025 Reliant Labs

// Package oauthhelper serves the localhost OAuth helper: the small HTTP
// surface a BROWSER calls to run a Claude/Codex OAuth flow on the machine it
// is running on.
//
// # Why a localhost listener is the whole point
//
// An OAuth provider redirects to `http://localhost:<port>/...`, and "localhost"
// resolves on the USER'S machine — the one the browser runs on. So the
// callback receiver must be co-located with the browser. Nothing else can
// stand in for it: not the API server (wrong machine), not a remote daemon
// (also the wrong machine), not the gateway (no browser at all).
//
// That makes this listener do double duty, and the second job is the
// non-obvious one:
//
//  1. it RECEIVES the OAuth callback, and
//  2. its reachability at 127.0.0.1 is the PROOF that whatever serves it is
//     on the same machine as the browser.
//
// Co-location cannot be asserted from the other end. A daemon knows its own
// hostname, instance id and platform, but nothing in its connection tells it
// which machine rendered the page — both legs terminate at the gateway, and
// behind NAT a dozen machines share one source address. A daemon that claimed
// "I am local" would be guessing, and the failure is ugly rather than loud:
// the browser redirects to localhost, reaches whatever IS listening there, and
// the authorization code goes somewhere it was never meant to go. So the
// browser probes, and a successful probe IS the answer.
//
// # Why the identity fields on /health exist
//
// A bare `{"status":"ok"}` proves only that SOMETHING holds port 19284. Any
// other dev server on that port answers a health probe the same way, and the
// UI would then offer an OAuth flow that silently fails. /health therefore
// names the product, the readiness, and the version, so the caller can tell
// "reliant is here" from "a port is here".
//
//forge:exclude-contract: the localhost OAuth helper HTTP SERVER (inbound: the browser calls it); its one outbound seam, the callback flow, is injected via Options
package oauthhelper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/reliant-labs/reliant/internal/auth/oauthcallback"
	"github.com/reliant-labs/reliant/internal/ownports"
	"github.com/reliant-labs/reliant/internal/version"
)

// DefaultPort is the fixed port the web app probes. It is FIXED on purpose:
// the browser has to know where to look before anything has told it, so this
// value is a published contract shared with frontends/web/src/lib/oauth-local.ts. Do not
// make it dynamic without changing that too.
const DefaultPort = 19284

// ServiceName is the `service` field on /health — the marker that
// distinguishes reliant from any other process holding this port.
const ServiceName = "reliant"

// hostedWebOrigins are every origin the hosted reliant web app is served on.
// It is ONE bundle on several hosts, so a helper that admits only one of them
// works from one tab and silently not from another: the browser drops a
// response without Access-Control-Allow-Origin, the availability probe reads
// nothing, and the Connect button never enables, while the helper itself
// served a 200 and has nothing to report.
//
//   - app.reliantlabs.io: the agent app, and frontends/web/src/lib/constants.ts's
//     DEFAULT_APP_URL / electron/release.config.json's VITE_APP_URL.
//   - forge.reliantlabs.io: the same bundle on a second custom domain,
//     retained for existing tabs and clients.
//
// Keep this in step with the first-party browser origins in control-plane's
// prod CORS_ORIGINS (deploy/kcl/prod/main.k, _cors_origins). The demo shell
// and the packaged desktop renderer (app://bundle) are deliberately absent:
// the demo signs nobody in, and the desktop app runs its own receiver.
//
// Exact origins, never a *.reliantlabs.io suffix: this surface starts a
// browser and hands back authorization codes, so only hosts that serve OUR
// bundle may call it.
var hostedWebOrigins = []string{
	"https://app.reliantlabs.io",
	"https://forge.reliantlabs.io",
}

// HealthResponse is the /health document. It is a stable contract with the web
// app's availability probe, so field names must not change casually.
type HealthResponse struct {
	// Status is "ok" when the helper can run a flow right now.
	Status string `json:"status"`
	// Service is always ServiceName. The field a caller checks to know that
	// RELIANT answered, rather than some other process on this port.
	Service string `json:"service"`
	// Ready reports whether an OAuth flow can start. Distinct from Status so a
	// future "reachable but not ready" state has somewhere to live without
	// breaking a client that only understands the two fields it has.
	Ready bool `json:"ready"`
	// Version is the reliant build serving this. Lets the UI warn about a
	// helper too old for a flow the app wants, and makes a bug report specific.
	Version string `json:"version"`
	// Source names which command is serving: "daemon" or "auth-serve". Purely
	// diagnostic — it answers "why is this already running?" without a process
	// hunt.
	Source string `json:"source"`
}

// Options configures a helper server.
type Options struct {
	// Port to listen on; 0 means DefaultPort.
	Port int
	// Source is the HealthResponse.Source value ("daemon" / "auth-serve").
	Source string
	// ExtraOrigins are additional allowed CORS origins beyond the defaults:
	// the process's configured web origins (WebOrigins) and any the caller
	// adds.
	ExtraOrigins []string
	// IdleTimeout closes the listener after this long with no request. Zero
	// means "stay up until Shutdown" — the `auth serve` foreground case, where
	// the user's Ctrl-C is the lifecycle.
	//
	// The daemon sets this: the port is opened ON DEMAND for one linking
	// session and must not outlive it. An always-listening localhost port that
	// starts browsers and returns authorization codes is a standing surface
	// nobody asked for, on every machine running a daemon.
	IdleTimeout time.Duration
	// OnIdle is called when IdleTimeout elapses, after the listener closes.
	// Lets the owner drop its reference so a later request re-opens cleanly.
	OnIdle func()
	// Logger receives the helper's lines: one per request, one per OAuth flow
	// start and finish, and the startup line. nil means the process default
	// (slog.Default at the time of each line), which is what the daemon wants;
	// `reliant auth serve` passes one writing to its terminal, so a user who
	// pastes that terminal shows us what the browser actually did.
	Logger *slog.Logger

	// runFlow runs one OAuth callback flow; nil means
	// oauthcallback.RunWithHooks. Unexported: production always lets the
	// provider decide the callback port. Tests substitute a flow bound to a
	// free port, so they do not contend for the real Codex port with every
	// other test binary.
	runFlow flowRunner
}

// flowRunner runs one OAuth callback flow to completion or cancellation. The
// zero Hooks is the fetch transport's flow (the helper opens the browser).
type flowRunner func(ctx context.Context, authorizeURLTemplate string, hooks oauthcallback.Hooks) (*oauthcallback.Result, error)

// Server is a running helper. Use Start to create one.
type Server struct {
	srv     *http.Server
	ln      net.Listener
	allowed map[string]bool
	source  string

	mu       sync.Mutex
	shutOnce bool
	// inFlight counts requests currently being served. An OAuth flow holds
	// /oauth/start open for as long as the user takes in the browser, so the
	// idle timer must never fire under one — "idle" means no request in
	// flight AND nothing since lastSeen.
	inFlight int
	lastSeen time.Time
	// flowCancel stops the OAuth flow currently holding the provider's
	// callback port, so a new attempt can take it. nil when no flow is
	// running. See cancelActiveFlow. The cause it is called with is what the
	// flow's finish line reports as its outcome.
	flowCancel context.CancelCauseFunc
	// flowGen identifies the current flow, so a finishing flow only clears
	// its OWN cancel rather than a newer one's.
	flowGen uint64
	// rejected is the set of refused origins already logged (noteRejectedOrigin).
	rejected map[string]bool

	idleTimeout time.Duration
	onIdle      func()
	stopIdle    chan struct{}

	runFlow flowRunner
	log     *slog.Logger
}

// logger is where the helper's lines go: Options.Logger, else the process
// default as it is NOW (the daemon installs its logger before any helper
// opens, but tests swap it).
func (s *Server) logger() *slog.Logger {
	if s.log != nil {
		return s.log
	}
	return slog.Default()
}

// Why a flow was cancelled, carried as the cancel cause so its finish line can
// say which of these ended it rather than a bare "context canceled".
var (
	// errFlowSuperseded: a newer /oauth/start took the callback port.
	errFlowSuperseded = errors.New("superseded by a newer sign-in attempt")
	// errHelperShutdown: the helper itself closed (Ctrl-C, idle timeout, the
	// UI closing it).
	errHelperShutdown = errors.New("helper shut down")
)

// cancelActiveFlow stops a previous OAuth flow and waits for the provider's
// callback port to come free.
//
// THE PORT IS NOT OURS TO CHOOSE. A provider redirects to a URI registered on
// its side — Codex's is fixed at 127.0.0.1:1455 (see oauthcallback.InferConfig)
// — so a second sign-in attempt needs the exact port the first one is sitting
// on. There is no fallback port to move to.
//
// The flow that holds it is the one whose browser the user closed. It is alive
// (its goroutine is blocked in oauthcallback.Run waiting for a callback) but it
// will never complete, and oauthcallback's own contention handling cannot help:
// tryReuseExistingListener is for joining a LIVE sibling flow and this one
// answers that probe, so the new attempt joins a flow that is never coming
// back; listenWithRetry is for waiting out a DYING flow and this one is not
// dying. An abandoned flow is a third state, and cancelling it is the only
// thing that releases the port.
//
// Called before starting a new flow rather than when the old one is abandoned,
// because abandonment has no event: a closed tab produces no request. The next
// attempt is the first moment anything knows the previous flow is unwanted.
func (s *Server) cancelActiveFlow(cause error) {
	s.mu.Lock()
	cancel := s.flowCancel
	s.flowCancel = nil
	s.mu.Unlock()
	if cancel == nil {
		return
	}
	s.logger().Info("cancelling a previous OAuth flow to free the provider callback port", "reason", cause.Error())
	cancel(cause)
}

// setActiveFlow records the cancel func for the flow about to run, returning
// the flow's number (for its log lines) and a release that clears it on
// completion. A flow that finishes normally must not leave a stale cancel
// behind for the next attempt to fire at.
func (s *Server) setActiveFlow(cancel context.CancelCauseFunc) (uint64, func()) {
	s.mu.Lock()
	s.flowGen++
	gen := s.flowGen
	s.flowCancel = cancel
	s.mu.Unlock()
	return gen, func() {
		s.mu.Lock()
		// Only clear if still ours. A newer flow may have replaced this one
		// (the user clicked Connect again); clearing its cancel would strand
		// the callback port exactly as before.
		if s.flowGen == gen {
			s.flowCancel = nil
		}
		s.mu.Unlock()
	}
}

// Addr returns the address the server is listening on.
func (s *Server) Addr() string {
	if s == nil || s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

// Start binds the helper port and serves in the background. It returns
// ErrPortInUse when the port is already held, which callers embedding this in
// a long-running process should treat as non-fatal — another reliant process
// (or a stale one) already provides the surface, and taking down the daemon
// over it would be a bad trade.
func Start(opts Options) (*Server, error) {
	port := opts.Port
	if port == 0 {
		port = DefaultPort
	}

	s := &Server{
		allowed:     buildAllowedOrigins(opts.ExtraOrigins),
		source:      opts.Source,
		lastSeen:    time.Now(),
		idleTimeout: opts.IdleTimeout,
		onIdle:      opts.OnIdle,
		stopIdle:    make(chan struct{}),
		runFlow:     opts.runFlow,
		log:         opts.Logger,
	}
	if s.runFlow == nil {
		s.runFlow = oauthcallback.RunWithHooks
	}

	// 127.0.0.1, never 0.0.0.0: this surface starts browsers and hands back
	// authorization codes, so it must not be reachable from the network.
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	ln, err := listenWithBriefRetry(addr)
	if err != nil {
		if isAddrInUse(err) {
			return nil, fmt.Errorf("%w: %s", ErrPortInUse, addr)
		}
		return nil, fmt.Errorf("listen on %s: %w", addr, err)
	}
	// A preview link must never reach the helper (internal/ownports).
	s.ln = ownports.Track(ln)
	s.srv = &http.Server{Handler: s.logRequests(s.handler()), ReadHeaderTimeout: 10 * time.Second}

	// The line that answers "which helper is this, and whom will it answer?"
	// before any request arrives. An outdated helper (one too old to answer
	// Chrome's Private Network preflight) and a missing origin are both
	// visible here without a single browser round trip.
	s.logger().Info("OAuth helper listening",
		"addr", ln.Addr().String(),
		"source", s.source,
		"version", version.Version,
		"allowed_origins", s.allowedOriginList(),
	)

	go func() {
		if serveErr := s.srv.Serve(s.ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			s.logger().Error("OAuth helper server stopped", "error", serveErr)
		}
	}()
	if s.idleTimeout > 0 {
		go s.watchIdle()
	}
	return s, nil
}

// watchIdle closes the listener once nothing has used it for idleTimeout.
// Polls at a fraction of the timeout rather than arming a timer per request:
// the resolution needed here is coarse, and a poll cannot leak a timer if a
// request finishes during shutdown.
func (s *Server) watchIdle() {
	tick := s.idleTimeout / 4
	if tick < time.Second {
		tick = time.Second
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-s.stopIdle:
			return
		case <-t.C:
			s.mu.Lock()
			idle := s.inFlight == 0 && time.Since(s.lastSeen) >= s.idleTimeout
			s.mu.Unlock()
			if !idle {
				continue
			}
			s.logger().Info("OAuth helper idle — closing the port", "idle_timeout", s.idleTimeout)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = s.Shutdown(ctx)
			cancel()
			if s.onIdle != nil {
				s.onIdle()
			}
			return
		}
	}
}

// track marks a request in flight for the duration of fn, so the idle timer
// cannot close the port under a long OAuth flow.
func (s *Server) track(fn func()) {
	s.mu.Lock()
	s.inFlight++
	s.lastSeen = time.Now()
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.inFlight--
		s.lastSeen = time.Now()
		s.mu.Unlock()
	}()
	fn()
}

// ErrPortInUse reports that the helper port is already bound.
var ErrPortInUse = errors.New("oauth helper port already in use")

// listenWithBriefRetry binds addr, waiting out a socket that is on its way
// down rather than failing the click.
//
// The case this exists for is the user's SECOND "Connect": the first flow was
// abandoned, the helper was force-closed to release it, and the replacement
// binds microseconds later. A forced Close severs connections immediately but
// the kernel does not always hand the socket back that fast, so a single
// net.Listen loses a race it would win a few milliseconds later — and the user
// sees "port already in use" on a machine where nothing is actually using it.
//
// Bounded and short: a genuine other holder (a standalone `reliant auth serve`)
// must still be reported promptly as ErrPortInUse, because deferring to it is
// a legitimate outcome rather than a failure. oauthcallback.listenWithRetry
// makes the same distinction for the provider callback port, for the same
// reason.
func listenWithBriefRetry(addr string) (net.Listener, error) {
	const (
		attempts = 10
		wait     = 25 * time.Millisecond
	)
	var lastErr error
	for i := range attempts {
		ln, err := net.Listen("tcp", addr)
		if err == nil {
			return ln, nil
		}
		lastErr = err
		if !isAddrInUse(err) {
			return nil, err
		}
		if i < attempts-1 {
			time.Sleep(wait)
		}
	}
	return nil, lastErr
}

// Shutdown stops the server gracefully. Safe to call more than once and from
// several goroutines — the idle watcher and the owner's defer race by design.
func (s *Server) Shutdown(ctx context.Context) error {
	if s == nil || s.srv == nil {
		return nil
	}
	s.mu.Lock()
	if s.shutOnce {
		s.mu.Unlock()
		return nil
	}
	s.shutOnce = true
	s.mu.Unlock()

	close(s.stopIdle)

	// Release the provider callback port too. Shutting the helper down while a
	// flow still holds 1455 would leave the daemon with no listener on 19284
	// and a stray goroutine owning the port the NEXT sign-in needs — the same
	// stranding this fix removes, reached by a different route (an idle
	// timeout, or the UI closing the helper when its panel unmounts).
	//
	// Deliberately before srv.Shutdown: the flow's own request is one of the
	// connections Shutdown waits on, so cancelling first lets it unwind rather
	// than being waited out.
	s.cancelActiveFlow(errHelperShutdown)

	return s.srv.Shutdown(ctx)
}

func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		s.track(func() {
			s.setCORS(w, r)
			writeJSON(w, http.StatusOK, HealthResponse{
				Status:  "ok",
				Service: ServiceName,
				Ready:   true,
				Version: version.Version,
				Source:  s.source,
			})
		})
	})

	mux.HandleFunc("OPTIONS /", func(w http.ResponseWriter, r *http.Request) {
		s.setCORS(w, r)
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /oauth/start", func(w http.ResponseWriter, r *http.Request) {
		// Tracked for the WHOLE flow: this handler blocks until the user
		// finishes in the browser, which can be minutes. Untracked, the idle
		// timer would close the port out from under an in-progress login.
		s.track(func() { s.handleOAuthStart(w, r) })
	})

	// The same flow for a browser that cannot fetch this helper at all
	// (Safari): it NAVIGATES here instead. See handleOAuthAuthorize.
	mux.HandleFunc("GET /oauth/authorize", func(w http.ResponseWriter, r *http.Request) {
		s.track(func() { s.handleOAuthAuthorize(w, r) })
	})

	return mux
}

func (s *Server) handleOAuthStart(w http.ResponseWriter, r *http.Request) {
	{
		s.setCORS(w, r)

		if origin := r.Header.Get("Origin"); origin != "" && !s.allowed[origin] {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "origin not allowed"})
			return
		}

		var req struct {
			AuthorizeURLTemplate string `json:"authorize_url_template"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
			return
		}
		if req.AuthorizeURLTemplate == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "authorize_url_template is required"})
			return
		}

		// Free the provider callback port before asking for it.
		//
		// A previous flow whose browser was closed is still sitting on it and
		// will never finish. Nothing signals that abandonment — a closed tab
		// sends nothing — so this click is the first moment we know the old
		// flow is unwanted. See cancelActiveFlow.
		s.cancelActiveFlow(errFlowSuperseded)

		// NOT r.Context(). The flow outlives its HTTP request on purpose:
		// tying it to the request means a dropped connection kills a login the
		// user may still be completing in the provider's tab, and — worse —
		// leaves the callback port held by a goroutine unwinding at a moment
		// nobody controls. Owning the lifetime explicitly is what makes
		// cancellation deterministic when the next attempt arrives.
		//
		// The request context still bounds the RESPONSE: if the browser is
		// gone, writeJSON below simply goes nowhere.
		flowCtx, cancelFlow := context.WithCancelCause(context.Background())
		flowID, releaseFlow := s.setActiveFlow(cancelFlow)
		provider := providerOf(req.AuthorizeURLTemplate)
		started := time.Now()
		s.logger().InfoContext(r.Context(), "OAuth flow started", "flow", flowID, "provider", provider)

		result, err := s.runFlow(flowCtx, req.AuthorizeURLTemplate, oauthcallback.Hooks{})
		// Read the cause BEFORE our own cancel below overwrites "still
		// running" with a plain Canceled.
		outcome := flowOutcome(err, context.Cause(flowCtx))
		releaseFlow()
		cancelFlow(nil)
		s.logFlowFinished(r.Context(), flowID, provider, outcome, time.Since(started), "browser_waiting", r.Context().Err() == nil)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

// Flow outcomes, as the "outcome" field of the "OAuth flow finished" line.
const (
	flowOK         = "ok"         // the provider redirected back with a code
	flowSuperseded = "superseded" // a newer attempt cancelled it (usually: the user closed the tab and clicked Connect again)
	flowShutdown   = "shutdown"   // the helper closed under it
	flowTimeout    = "timeout"    // a deadline ran out before the provider redirected back
	flowCancelled  = "cancelled"  // cancelled for any other reason
	flowError      = "error"      // the provider refused, the browser could not open, or the callback port was unavailable
)

// flowOutcome names how a flow ended. The helper imposes no deadline of its
// own (a sign-in takes human time), so an abandoned flow ends as superseded
// or shutdown rather than timeout.
func flowOutcome(err, cause error) string {
	switch {
	case err == nil:
		return flowOK
	case errors.Is(cause, errFlowSuperseded):
		return flowSuperseded
	case errors.Is(cause, errHelperShutdown):
		return flowShutdown
	case errors.Is(cause, errFlowTimedOut):
		return flowTimeout
	case errors.Is(err, context.DeadlineExceeded):
		return flowTimeout
	case errors.Is(err, context.Canceled):
		return flowCancelled
	default:
		return flowError
	}
}

// logFlowFinished writes the one line per flow that says how it ended. It
// carries the provider and allowlisted outcome, never the authorize URL, the
// code, state, result or raw error: callback errors can contain provider-supplied
// text, including credentials.
//
// extra carries the transport's own attribute. For POST /oauth/start it is
// browser_waiting: whether the page that asked is still connected. false
// means the answer goes nowhere (the tab was closed or navigated away), which
// is the difference between "the sign-in failed" and "nobody was there to
// receive it". A navigated flow has no waiting request: the browser carried
// the answer itself, so it says transport=navigation instead.
func (s *Server) logFlowFinished(ctx context.Context, flowID uint64, provider, outcome string, took time.Duration, extra ...any) {
	attrs := append([]any{
		"flow", flowID,
		"provider", provider,
		"outcome", outcome,
		"duration_ms", took.Milliseconds(),
	}, extra...)
	switch outcome {
	case flowOK, flowSuperseded, flowShutdown, flowCancelled:
		s.logger().InfoContext(ctx, "OAuth flow finished", attrs...)
	default:
		s.logger().WarnContext(ctx, "OAuth flow finished", attrs...)
	}
}

// providerOf names the OAuth provider from the authorize URL's host, the same
// test oauthcallback.InferConfig uses. Only this name is logged; the URL
// itself carries the PKCE challenge and state.
func providerOf(authorizeURLTemplate string) string {
	host := authorizeURLTemplate
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	if i := strings.IndexAny(host, "/?#"); i >= 0 {
		host = host[:i]
	}
	host = strings.ToLower(host)
	switch {
	case strings.Contains(host, "claude.ai"), strings.Contains(host, "anthropic.com"):
		return "claude"
	case strings.Contains(host, "auth.openai.com"):
		return "codex"
	case host == "accounts.google.com":
		return "antigravity"
	default:
		return "other"
	}
}

// logRequests writes one line per request: what the browser asked, from
// where, whether this helper admitted that origin, whether it was Chrome's
// Private Network preflight (and whether it was answered), and the status
// and time it got. A failed probe in the web app is opaque by design (the
// browser hides why), so this line is the other half of that story: no line
// at all means the browser never reached the helper.
func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)

		origin := r.Header.Get("Origin")
		pnaPreflight := r.Method == http.MethodOptions &&
			r.Header.Get("Access-Control-Request-Private-Network") == "true"
		s.logger().InfoContext(r.Context(), "OAuth helper request",
			"method", r.Method,
			"path", clip(r.URL.Path, maxLoggedField),
			"origin", clip(origin, maxLoggedField),
			"origin_allowed", origin != "" && s.allowed[origin],
			"private_network_preflight", pnaPreflight,
			"private_network_answered", rec.Header().Get("Access-Control-Allow-Private-Network") == "true",
			"status", rec.status,
			"duration_ms", time.Since(started).Milliseconds(),
		)
	})
}

// maxLoggedField caps the request-controlled strings a line carries (path,
// origin): anything on the machine can send this port a request.
const maxLoggedField = 200

func clip(v string, limit int) string {
	if len(v) <= limit {
		return v
	}
	return v[:limit] + "…"
}

// statusRecorder remembers the status a handler wrote, for the request line.
type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (r *statusRecorder) WriteHeader(code int) {
	if !r.wroteHeader {
		r.status = code
		r.wroteHeader = true
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	r.wroteHeader = true
	return r.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the real writer.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// allowedOriginList is the allowlist, sorted, for the startup line.
func (s *Server) allowedOriginList() []string {
	out := make([]string, 0, len(s.allowed))
	for o := range s.allowed {
		out = append(out, o)
	}
	slices.Sort(out)
	return out
}

func (s *Server) setCORS(w http.ResponseWriter, r *http.Request) {
	origin := r.Header.Get("Origin")
	switch {
	case origin == "":
	case s.allowed[origin]:
		w.Header().Set("Access-Control-Allow-Origin", origin)
		// Private Network Access: Chrome preflights a public page's request to
		// a loopback address with Access-Control-Request-Private-Network and
		// refuses the request unless the preflight answers it. Only for an
		// allowed origin — the header is a grant, not a courtesy.
		if r.Header.Get("Access-Control-Request-Private-Network") == "true" {
			w.Header().Set("Access-Control-Allow-Private-Network", "true")
		}
	default:
		s.noteRejectedOrigin(origin)
	}
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
}

// noteRejectedOrigin logs, once per origin, a caller this helper refused.
//
// A refused CORS probe is otherwise invisible from this end: the helper
// answers 200, the browser discards the body, and the web app only sees "no
// helper" — so the user is told to start a helper that is already running.
// Once per origin because the web app polls every few seconds.
func (s *Server) noteRejectedOrigin(origin string) {
	s.mu.Lock()
	if s.rejected == nil {
		s.rejected = make(map[string]bool)
	}
	seen := s.rejected[origin]
	s.rejected[origin] = true
	s.mu.Unlock()
	if seen {
		return
	}
	s.logger().Warn("OAuth helper refused a browser origin; the page will not see this helper. "+
		"Add it with RELIANT_WEB_ORIGIN if it is a reliant web app you run", "origin", origin)
}

// WebOrigins is the process's configured web origins in the form
// Options.ExtraOrigins takes: the RELIANT_WEB_ORIGIN entries, and the loopback
// origins of the dev web server's FRONTEND_PORT (CLIConfig's web block).
//
// They are load-bearing rather than a convenience: the web dev server's port
// is allocated per worktree (the dev stack's FRONTEND_PORT), so a worktree's
// Vite origin is never one of the static defaults. Both hosts — `auth serve`
// and the daemon-hosted helper — pass them, so neither 403s a request the
// other allows with an error that names the origin and not the reason.
// FRONTEND_PORT is what forge publishes for the dev web server and what the
// Electron main process already reads, so a worktree stack works without
// anyone also setting RELIANT_WEB_ORIGIN to the same number.
func WebOrigins(origins []string, frontendPort string) []string {
	out := append([]string(nil), origins...)
	if p := strings.TrimSpace(frontendPort); p != "" {
		out = append(out,
			"http://localhost:"+p,
			"http://127.0.0.1:"+p,
		)
	}
	return out
}

// buildAllowedOrigins is the CORS/CSRF allowlist, whose only legitimate caller
// is the reliant web app: the static defaults plus extra (WebOrigins and the
// caller's own).
func buildAllowedOrigins(extra []string) map[string]bool {
	origins := append([]string(nil), hostedWebOrigins...)
	origins = append(origins,
		"http://localhost:5173", // vite dev default (frontends/web/README.md)
		"http://localhost:3000", // common dev port (frontends/web/src/routes.tsx)
	)
	origins = append(origins, extra...)

	set := make(map[string]bool, len(origins))
	for _, o := range origins {
		if o = strings.TrimSpace(o); o != "" {
			set[o] = true
		}
	}
	return set
}

// isAddrInUse reports whether a listen error is "port already taken".
// Matched on the syscall errno rather than the message where possible;
// net.Listen wraps it in *net.OpError → *os.SyscallError, so errors.Is reaches
// it. The string check is the fallback for platforms/wrappers that do not
// surface the errno.
func isAddrInUse(err error) bool {
	return errors.Is(err, syscall.EADDRINUSE) ||
		strings.Contains(strings.ToLower(err.Error()), "address already in use")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
