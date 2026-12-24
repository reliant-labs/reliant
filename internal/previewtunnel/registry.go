// Copyright (c) 2026 Reliant Labs
package previewtunnel

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/nats-io/nats.go"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"go.opentelemetry.io/otel/metric"
	"golang.org/x/time/rate"

	"github.com/reliant-labs/reliant/internal/daemonquery"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/natsutil"
)

// The caps' defaults (GatewayConfig preview_tunnel_max_*), for a Config that
// names none.
const (
	// DefaultMaxConnections is how many connections (requests in flight and
	// open WebSockets) one machine may have through its tunnel. A dev
	// server's cold page load requests hundreds of modules at once, and the
	// proxy holds one connection per request in flight, so it is generous.
	DefaultMaxConnections = 256
	// DefaultMaxBytesPerSecond is one machine's bandwidth in each direction:
	// 16 MiB/s, far past what a dev preview needs, low enough that one
	// machine cannot take a replica's network.
	DefaultMaxBytesPerSecond = 16 << 20
	// DefaultMaxConnectionAge is how long one forwarded connection (a
	// request, an open WebSocket, an event stream) may stay open on the
	// grant it was opened with; GatewayConfig
	// preview_tunnel_max_connection_age.
	DefaultMaxConnectionAge = 12 * time.Hour
)

// Config configures a Registry.
type Config struct {
	// Endpoint is the "<host>:<port>" this replica answers lookups with:
	// where workspace-proxy reaches its tunnel listener (ResolveEndpoint).
	// Empty answers no lookups, so no request is ever routed here.
	Endpoint string
	// Grants verifies the preview grant every request carries (grant.go).
	// No keys refuses every request.
	Grants GrantConfig
	// URLTemplate is a machine's preview URL with a literal "{port}"
	// placeholder, named to its daemon when its tunnel opens. Nil names none.
	URLTemplate func(daemonID string) string
	// MaxConnectionAge ends a forwarded connection (an open WebSocket, an
	// event stream, a slow request) this long after it opened; 0 is
	// DefaultMaxConnectionAge. A grant is checked when the connection
	// opens, so this bounds how long one grant keeps a connection open.
	MaxConnectionAge time.Duration
	// MaxConnections caps one machine's connections; 0 is
	// DefaultMaxConnections.
	MaxConnections int
	// MaxBytesPerSecond caps one machine's bandwidth in each direction; 0 is
	// DefaultMaxBytesPerSecond.
	MaxBytesPerSecond int64
	// MeterProvider records the tunnel metrics; nil is otel's global one.
	MeterProvider metric.MeterProvider
}

// Registry holds the preview tunnels this gateway replica serves, answers
// the lookup for each (daemonquery.SubjectPreviewTunnel), and forwards
// workspace-proxy's requests through them (ServeHTTP).
//
// One tunnel per daemon: a newer one replaces the older. A draining tunnel
// (Tunnel.Drain) stops answering lookups and taking requests at once, but
// keeps serving the requests in flight on it.
type Registry struct {
	cfg    Config
	grants *grantVerifier
	meters *meters
	// lookups is this replica's one subscription to every machine's lookup;
	// nil when it answers none.
	lookups *natsutil.Subscription

	mu sync.Mutex
	// routes is the tunnel each daemon's requests go to: the newest, until
	// it drains.
	routes map[string]*Tunnel
	// live is every tunnel not yet closed, draining ones included: what a
	// revocation ends.
	live map[*Tunnel]struct{}

	// draining is set by the first tunnel's drain: the replica is going
	// away, and takes no new tunnel.
	draining atomic.Bool
}

// NewRegistry returns a registry answering lookups on nc. A nil nc answers
// none (a test serving requests directly).
//
// It subscribes once, for every machine, and survives the broker refusing it:
// the grant is control-plane's (deploy/nats/permissions.yaml) and may land
// after this gateway does. A subscription per tunnel would stay deaf until
// its machine happened to reconnect.
func NewRegistry(cfg Config, nc *nats.Conn) (*Registry, error) {
	if cfg.MaxConnections <= 0 {
		cfg.MaxConnections = DefaultMaxConnections
	}
	if cfg.MaxBytesPerSecond <= 0 {
		cfg.MaxBytesPerSecond = DefaultMaxBytesPerSecond
	}
	if cfg.MaxConnectionAge <= 0 {
		cfg.MaxConnectionAge = DefaultMaxConnectionAge
	}
	grants, err := newGrantVerifier(cfg.Grants)
	switch {
	case err != nil:
		// A gateway serves every machine's daemon stream; a preview key it
		// cannot read refuses previews, not the gateway.
		logging.Error(logPrefix+" Preview grant keys are misconfigured: the tunnel listener refuses every request", "error", err)
	case grants == nil:
		logging.Warn(logPrefix + " No preview grant keys (PREVIEW_GRANT_KEYS): the tunnel listener refuses every request")
	}
	if cfg.Endpoint == "" {
		logging.Warn(logPrefix + " No tunnel endpoint to advertise: this replica answers no preview tunnel lookups")
	}
	r := &Registry{
		cfg:    cfg,
		grants: grants,
		meters: newMeters(cfg.MeterProvider),
		routes: make(map[string]*Tunnel),
		live:   make(map[*Tunnel]struct{}),
	}
	if nc == nil || cfg.Endpoint == "" {
		return r, nil
	}
	payload, err := json.Marshal(daemonquery.PreviewTunnelEndpoint{Endpoint: cfg.Endpoint})
	if err != nil {
		return nil, fmt.Errorf("preview tunnels: encode the endpoint: %w", err)
	}
	r.lookups, err = natsutil.SubscribeWithRecovery(nc, daemonquery.SubjectPreviewTunnelAll, func(msg *nats.Msg) {
		r.answerLookup(msg, payload)
	})
	if err != nil {
		return nil, fmt.Errorf("preview tunnels: %w", err)
	}
	return r, nil
}

// answerLookup answers a lookup for a machine whose tunnel takes requests
// here, and is silent for any other: the caller hears the replica that holds
// it, or times out. A machine that has gone quiet is one of the others: a
// laptop that changed networks may already hold a tunnel on another replica,
// and the first answer wins.
func (r *Registry) answerLookup(msg *nats.Msg, payload []byte) {
	t := r.route(daemonquery.PreviewTunnelDaemonID(msg.Subject))
	if msg.Reply == "" || t == nil || !t.heardRecently() {
		return
	}
	if err := msg.Respond(payload); err != nil {
		logging.Debug(logPrefix+" Could not answer a tunnel lookup", "daemonID", t.daemonID, "error", err)
	}
}

// The reasons a tunnel ends, as the stream status its daemon receives.
var (
	// errReplaced: a newer tunnel for the same daemon reached this replica.
	errReplaced = svcerr.Unavailable("a newer preview tunnel for this machine replaced this one")
	// errDraining: this replica is going away; open another tunnel.
	errDraining = svcerr.Unavailable("daemon-gateway is draining; open the preview tunnel on another replica")
	// errSessionEnded: the yamux session ended (the stream broke, or the
	// keepalive found the far end gone).
	errSessionEnded = svcerr.Unavailable("the preview tunnel session ended")
)

// ErrDraining is what Attach returns on a draining replica.
var ErrDraining = errDraining

// errRevoked is the status a revoked machine's tunnel ends with.
func errRevoked(reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "access revoked"
	}
	return svcerr.Unauthenticated("daemon-gateway ended this preview tunnel: " + reason +
		"; the credential it connected with no longer authenticates")
}

// URLTemplate is the preview URL to name to daemonID's daemon as it opens a
// tunnel; "" while this replica could not serve a request through it (no
// grant keys, or no endpoint for a lookup to find), so the daemon offers no
// links that lead nowhere.
func (r *Registry) URLTemplate(daemonID string) string {
	if r.grants == nil || r.cfg.Endpoint == "" || r.cfg.URLTemplate == nil {
		return ""
	}
	return r.cfg.URLTemplate(daemonID)
}

// Draining reports whether this replica has begun to drain its tunnels.
func (r *Registry) Draining() bool { return r.draining.Load() }

// Attach serves a tunnel over conn, the gateway's end of an acknowledged
// ConnectPreviewTunnel stream, for daemonID (whose identity the caller has
// already checked), replacing any older tunnel for it here. The tunnel ends
// when its session does, when it is replaced, drained and idle, or revoked;
// Done says when, Err why.
func (r *Registry) Attach(daemonID, userID string, conn net.Conn) (*Tunnel, error) {
	if r.draining.Load() {
		return nil, errDraining
	}
	heard := &heardConn{Conn: conn}
	heard.at.Store(time.Now().UnixNano())
	session, err := yamux.Client(heard, YamuxConfig())
	if err != nil {
		return nil, svcerr.WithCause(svcerr.Internal("preview tunnel: could not start its session"), err)
	}
	t := r.newTunnel(daemonID, userID, session)
	t.heard = heard

	r.mu.Lock()
	old := r.routes[daemonID]
	r.routes[daemonID] = t
	r.live[t] = struct{}{}
	r.mu.Unlock()
	r.meters.open.Add(context.Background(), 1)

	if old != nil {
		old.close(errReplaced)
	}
	go func() {
		<-session.CloseChan()
		t.close(errSessionEnded)
	}()
	logging.Info(logPrefix+" Preview tunnel attached", "daemonID", daemonID, "userID", userID)
	return t, nil
}

// Disconnect ends every tunnel this replica holds for daemonID, draining
// ones included: the control plane's disconnect command (a revoked
// credential, an operator who left the org), which every replica hears.
// Reports whether it ended any.
func (r *Registry) Disconnect(daemonID, reason string) bool {
	daemonID = strings.TrimSpace(daemonID)
	if daemonID == "" {
		return false
	}
	var ended []*Tunnel
	r.mu.Lock()
	for t := range r.live {
		if t.daemonID == daemonID {
			ended = append(ended, t)
		}
	}
	r.mu.Unlock()
	for _, t := range ended {
		t.close(errRevoked(reason))
	}
	if len(ended) > 0 {
		logging.Info(logPrefix+" Ended a preview tunnel on the control plane's disconnect command",
			"daemonID", daemonID, "reason", reason)
	}
	return len(ended) > 0
}

// Close ends every tunnel. The gateway's last word on them, after its
// listener has drained.
func (r *Registry) Close(context.Context) error {
	r.draining.Store(true)
	r.lookups.Stop()
	r.mu.Lock()
	all := make([]*Tunnel, 0, len(r.live))
	for t := range r.live {
		all = append(all, t)
	}
	r.mu.Unlock()
	for _, t := range all {
		t.close(errDraining)
	}
	return nil
}

// route is the tunnel daemonID's requests go to here, or nil.
func (r *Registry) route(daemonID string) *Tunnel {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.routes[daemonID]
}

// unroute stops sending daemonID's requests and lookups to t, if they still
// go there.
func (r *Registry) unroute(t *Tunnel) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.routes[t.daemonID] == t {
		delete(r.routes, t.daemonID)
	}
}

// forget drops a closed tunnel.
func (r *Registry) forget(t *Tunnel) {
	r.unroute(t)
	r.mu.Lock()
	delete(r.live, t)
	r.mu.Unlock()
}

// ServeHTTP is the tunnel listener's handler: workspace-proxy's forwarded
// preview request, `<METHOD> /<userPort>/<path>` with the X-Reliant-Tunnel-*
// headers, sent through the machine's tunnel. Before anything else it checks
// the request's preview grant (grant.go): signed by a configured key, for
// exactly the machine the request names and the port its path starts with.
// Both tunnel headers are removed before the request goes on, no request
// trailer goes on, and the forwarded connection ends MaxConnectionAge after
// it opened.
func (r *Registry) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	authz, authzOK := singleHeader(req.Header, HeaderAuthorization)
	daemonID, daemonOK := singleHeader(req.Header, HeaderDaemon)
	req.Header.Del(HeaderAuthorization)
	req.Header.Del(HeaderDaemon)
	switch {
	case authzOK == headerRepeated || daemonOK != headerOne:
		r.refuse(w, req, http.StatusBadRequest, refusalBadRequest, "", "")
		return
	case authzOK == headerAbsent:
		r.refuseGrant(w, req, http.StatusUnauthorized, GrantMissing, "")
		return
	}
	port, ok := RequestPort(req)
	if !ok {
		r.refuse(w, req, http.StatusBadRequest, refusalBadRequest, "", "")
		return
	}
	token, ok := strings.CutPrefix(authz, "Bearer ")
	if !ok || token == "" || strings.ContainsAny(token, " \t") {
		r.refuseGrant(w, req, http.StatusUnauthorized, GrantMissing, "")
		return
	}
	grant, reason, kid := r.grants.verify(token)
	switch {
	case grant == nil:
		r.refuseGrant(w, req, http.StatusUnauthorized, reason, kid)
		return
	case grant.MachineID != daemonID:
		r.refuseGrant(w, req, http.StatusForbidden, GrantOtherMachine, kid)
		return
	case grant.Port != port:
		r.refuseGrant(w, req, http.StatusForbidden, GrantOtherPort, kid)
		return
	}

	t := r.route(daemonID)
	if t == nil || !t.heardRecently() {
		r.refuse(w, req, http.StatusServiceUnavailable, refusalNoTunnel, ErrorNoTunnel, "")
		return
	}
	switch t.acquire() {
	case acquireClosed:
		r.refuse(w, req, http.StatusServiceUnavailable, refusalNoTunnel, ErrorNoTunnel, "")
		return
	case acquireAtCap:
		r.refuse(w, req, http.StatusTooManyRequests, refusalLimit, ErrorLimit, "")
		return
	}
	defer t.release()
	// The grant was checked as the connection opened, so the connection
	// ends MaxConnectionAge later, whatever it is doing then. Its context
	// ends: the transport closes the machine's end, which releases a read or
	// write waiting for bandwidth (meteredConn), and an upgraded connection
	// (a WebSocket) is closed on the client's side (ageLimitedWriter). A
	// response still going to a client that stopped reading meets its write
	// deadline, a moment later so that the answer saying the age was reached
	// (proxyError) can still be written.
	deadline := time.Now().Add(r.cfg.MaxConnectionAge)
	ctx, cancel := context.WithDeadlineCause(req.Context(), deadline, errMaxAge)
	defer cancel()
	rc := http.NewResponseController(w) // deadlines unsupported only off a real server
	_ = rc.SetWriteDeadline(deadline.Add(maxAgeAnswerGrace))
	if req.Body != nil && req.Body != http.NoBody {
		// A body the client stops sending must not hold the connection
		// either. This deadline only ever bounds reading this request's
		// body: the server clears it once the body has been read to its end,
		// before it reads anything else from the connection, and a hijack
		// clears it too. A request with no body gets none, so the server's
		// watch for the client going away is never cut short by it.
		_ = rc.SetReadDeadline(deadline)
	}
	req = req.WithContext(ctx)
	r.meters.requests.Add(req.Context(), 1)
	t.requests.Add(1)
	t.proxy.ServeHTTP(ageLimitedWriter{ResponseWriter: w, ctx: ctx}, req)
}

// errMaxAge is why a forwarded connection's context ends at
// MaxConnectionAge.
var errMaxAge = errors.New("the preview connection reached its maximum age")

// maxAgeAnswerGrace is how long past the maximum age a response may still
// be written: long enough for a short answer, too short to matter.
const maxAgeAnswerGrace = time.Second

// ageLimitedWriter is the ResponseWriter the proxy answers through. A
// connection the proxy hijacks for an upgrade is closed when ctx ends: the
// server's deadlines stop at the hijack, and the proxy's copy loops could
// otherwise wait on a client that neither reads nor sends.
type ageLimitedWriter struct {
	http.ResponseWriter
	ctx context.Context
}

func (w ageLimitedWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w ageLimitedWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, brw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	context.AfterFunc(w.ctx, func() { _ = conn.Close() })
	return conn, brw, nil
}

// headerCount is how many values a request carried for a header.
type headerCount int

const (
	headerAbsent headerCount = iota
	headerOne
	headerRepeated
)

// singleHeader is name's one value. Repeated, or present but empty, is not
// one value: a request must not leave the listener to choose.
func singleHeader(h http.Header, name string) (string, headerCount) {
	switch vals := h.Values(name); {
	case len(vals) == 0:
		return "", headerAbsent
	case len(vals) > 1:
		return "", headerRepeated
	case vals[0] == "":
		return "", headerAbsent
	default:
		return vals[0], headerOne
	}
}

// RequestPort is the port a forwarded request's path starts with, read from
// the path exactly as the listener forwards it (URL.EscapedPath, which is
// what the machine receives): `/<port>` or `/<port>/...`, the port a decimal
// 1-65535 with no sign or leading zero. A request in any other form is
// refused, as is a path the machine or a server behind it could read as
// another: an encoded slash or backslash, a backslash, or a "." or ".."
// segment, encoded or not.
func RequestPort(req *http.Request) (int, bool) {
	if !strings.HasPrefix(req.RequestURI, "/") {
		return 0, false // absolute-form, authority-form or "*"
	}
	path := req.URL.EscapedPath()
	seg, rest, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	port, ok := parseGrantPort([]byte(seg))
	if !ok || !strings.HasPrefix(path, "/") {
		return 0, false
	}
	lower := strings.ToLower(path)
	if strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") || strings.Contains(path, "\\") {
		return 0, false
	}
	for _, s := range strings.Split(rest, "/") {
		switch strings.ReplaceAll(strings.ToLower(s), "%2e", ".") {
		case ".", "..":
			return 0, false
		}
	}
	return port, true
}

// refuseGrant refuses a request whose grant does not let it through. The log
// line carries the reason and the grant's key id, never the grant.
func (r *Registry) refuseGrant(w http.ResponseWriter, req *http.Request, status int, reason, kid string) {
	logging.InfoContext(req.Context(), logPrefix+" Refused a request's preview grant", "reason", reason, "kid", kid)
	metric := refusalUnauthorized
	if status == http.StatusForbidden {
		metric = refusalForbidden
	}
	r.refuse(w, req, status, metric, ErrorGrant, reason)
}

func (r *Registry) refuse(w http.ResponseWriter, req *http.Request, status int, reason refusal, tunnelError, detail string) {
	r.meters.refuse(req.Context(), reason)
	if tunnelError != "" {
		w.Header().Set(HeaderError, tunnelError)
	}
	body := string(reason)
	if detail != "" {
		body += ": " + detail
	}
	http.Error(w, body, status)
}

// Tunnel is one machine's preview tunnel on this replica.
type Tunnel struct {
	r        *Registry
	daemonID string
	userID   string
	session  *yamux.Session
	heard    *heardConn
	proxy    *httputil.ReverseProxy
	// transport dials one yamux stream per request (no keep-alive), so a
	// connection is a request in flight or an open WebSocket.
	transport *http.Transport
	toMachine *rate.Limiter
	fromMach  *rate.Limiter
	// ctx ends when the tunnel closes, releasing anything waiting on its
	// bandwidth.
	ctx    context.Context
	cancel context.CancelFunc
	opened time.Time

	mu     sync.Mutex
	active int
	// pendingOpens counts the stream opens in progress (maxPendingOpens).
	pendingOpens int
	draining     bool
	closed       bool
	err          error
	done         chan struct{}

	requests  atomic.Int64
	bytesTo   atomic.Int64
	bytesFrom atomic.Int64
}

func (r *Registry) newTunnel(daemonID, userID string, session *yamux.Session) *Tunnel {
	ctx, cancel := context.WithCancel(context.Background())
	burst := burstFor(r.cfg.MaxBytesPerSecond)
	t := &Tunnel{
		r:         r,
		daemonID:  daemonID,
		userID:    userID,
		session:   session,
		toMachine: rate.NewLimiter(rate.Limit(r.cfg.MaxBytesPerSecond), burst),
		fromMach:  rate.NewLimiter(rate.Limit(r.cfg.MaxBytesPerSecond), burst),
		ctx:       ctx,
		cancel:    cancel,
		opened:    time.Now(),
		done:      make(chan struct{}),
	}
	t.transport = &http.Transport{
		DialContext:       t.dial,
		DisableKeepAlives: true,
		// The user's dev server speaks HTTP/1.1, and WebSockets need it.
		ForceAttemptHTTP2: false,
		// No ResponseHeaderTimeout: a dev server may compile for a long
		// time before its first byte (vite's cold transform, next dev).
		ExpectContinueTimeout: time.Second,
	}
	t.proxy = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = "http"
			// A label only: dial opens a stream on the session, whatever the
			// address. The path, /<userPort>/..., goes on as it came; the
			// daemon's forwarder reads the port off it.
			pr.Out.URL.Host = "preview-tunnel"
			pr.Out.Host = pr.In.Host
			// workspace-proxy is the trust boundary and already set the
			// real client, host and proto; keep them (Rewrite strips them).
			for _, key := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto"} {
				if vals := pr.In.Header.Values(key); len(vals) > 0 {
					pr.Out.Header[key] = vals
				}
			}
			// No request trailers go on, the tunnel's own names included:
			// the outgoing request has none to announce, and values the
			// incoming body fills in as it is read land on pr.In, not here.
			// Response trailers are untouched.
			pr.Out.Trailer = nil
		},
		Transport: t.transport,
		// SSE and streamed HTML go out as the server writes them.
		FlushInterval: -1,
		// Only the gateway says why it refused a request: a user's server
		// sending the header must not make workspace-proxy retry.
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Del(HeaderError)
			return nil
		},
		ErrorHandler: t.proxyError,
		ErrorLog:     proxyErrorLog,
	}
	return t
}

// burstFor is the token bucket's burst for a rate: a tenth of a second's
// worth, at least 64 KiB, so one frame is never larger than the bucket.
func burstFor(bytesPerSecond int64) int {
	return int(max(bytesPerSecond/10, 64<<10))
}

// Done is closed when the tunnel has ended.
func (t *Tunnel) Done() <-chan struct{} { return t.done }

// Err is why the tunnel ended, as the status its stream ends with; nil
// before it has.
func (t *Tunnel) Err() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.err
}

// DaemonID is the machine the tunnel carries previews for.
func (t *Tunnel) DaemonID() string { return t.daemonID }

// Drain moves the machine off this replica: the tunnel stops answering
// lookups and taking new requests at once, yamux GoAway tells the daemon to
// open a tunnel elsewhere, and the tunnel ends once the requests in flight
// on it have finished (or the listener's drain ends its stream first). From
// the first Drain on, the replica takes no new tunnel.
func (t *Tunnel) Drain() {
	t.r.draining.Store(true)
	t.r.unroute(t)
	t.mu.Lock()
	if t.closed || t.draining {
		t.mu.Unlock()
		return
	}
	t.draining = true
	idle := t.active == 0
	t.mu.Unlock()
	if err := t.session.GoAway(); err != nil {
		logging.Debug(logPrefix+" Could not send GoAway on a draining tunnel", "daemonID", t.daemonID, "error", err)
	}
	logging.Info(logPrefix+" Draining: told the daemon to move its preview tunnel", "daemonID", t.daemonID, "inFlight", !idle)
	if idle {
		t.close(errDraining)
	}
}

// Close ends the tunnel with reason (nil: the session ended).
func (t *Tunnel) Close(reason error) {
	if reason == nil {
		reason = errSessionEnded
	}
	t.close(reason)
}

type acquireResult int

const (
	acquired acquireResult = iota
	acquireClosed
	acquireAtCap
)

// acquire takes one of the machine's connections for a request. A draining
// tunnel takes none: a request that found it just before it drained is
// refused as having no tunnel, and workspace-proxy resolves again.
func (t *Tunnel) acquire() acquireResult {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.draining {
		return acquireClosed
	}
	if t.active >= t.r.cfg.MaxConnections {
		return acquireAtCap
	}
	t.active++
	return acquired
}

// release gives a connection back; a draining tunnel ends with its last.
func (t *Tunnel) release() {
	t.mu.Lock()
	t.active--
	last := t.draining && t.active == 0
	t.mu.Unlock()
	if last {
		t.close(errDraining)
	}
}

func (t *Tunnel) close(reason error) {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	t.err = reason
	t.mu.Unlock()

	t.r.forget(t)
	t.cancel()
	_ = t.session.Close()
	t.transport.CloseIdleConnections()
	close(t.done)
	t.r.meters.open.Add(context.Background(), -1)
	logging.Info(logPrefix+" Preview tunnel ended",
		"daemonID", t.daemonID, "userID", t.userID, "reason", reason.Error(),
		"openFor", time.Since(t.opened).Round(time.Second).String(),
		"requests", t.requests.Load(), "bytesToMachine", t.bytesTo.Load(), "bytesFromMachine", t.bytesFrom.Load())
}

// errNoSession is a dial on a tunnel whose session has ended.
var errNoSession = errors.New("preview tunnel session is gone")

// errOpensStuck is a dial refused because the tunnel already has its most
// stream opens pending (maxPendingOpens).
var errOpensStuck = errors.New("preview tunnel: too many stream opens are pending")

// stuckOpenAllowance is how many stream opens beyond MaxConnections one
// tunnel may have pending. An open cannot be cancelled: it waits until the
// session opens it or ends, whatever happened to the request that started it.
// A live request holds a connection, so live opens are at most
// MaxConnections; past that, the extra pending opens are ones whose requests
// gave up, which says the session is not opening streams. A handful of those
// is evidence enough, so the tunnel then refuses new requests at once
// (limit) rather than start opens that would only pile up.
const stuckOpenAllowance = 8

// maxPendingOpens is the most stream opens t may have pending at once.
func (t *Tunnel) maxPendingOpens() int { return t.r.cfg.MaxConnections + stuckOpenAllowance }

// dial opens one yamux stream: one HTTP connection to the daemon's
// forwarder. It holds a place under maxPendingOpens from before the open
// until the open itself returns, when the session opens the stream (for a
// request that gave up, net/http then closes it) or ends.
func (t *Tunnel) dial(context.Context, string, string) (net.Conn, error) {
	t.mu.Lock()
	if t.pendingOpens >= t.maxPendingOpens() {
		t.mu.Unlock()
		return nil, errOpensStuck
	}
	t.pendingOpens++
	t.mu.Unlock()
	stream, err := t.session.Open()
	t.mu.Lock()
	t.pendingOpens--
	t.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errNoSession, err)
	}
	ctx, cancel := context.WithCancel(t.ctx)
	return &meteredConn{Conn: stream, t: t, ctx: ctx, cancel: cancel}, nil
}

func (t *Tunnel) proxyError(w http.ResponseWriter, req *http.Request, err error) {
	if errors.Is(context.Cause(req.Context()), errMaxAge) {
		// No answer from the machine before the connection's maximum age
		// (a stream that could not open, a server that never answered).
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusGatewayTimeout)
		_, _ = w.Write([]byte("the preview connection reached its maximum age; reload to open another\n"))
		return
	}
	// Judged by the request's own context, not the error: a tunnel that closed
	// while the request waited for bandwidth is context.Canceled too, and
	// returning without an answer there would send the client an empty 200.
	if req.Context().Err() != nil {
		return // the client left
	}
	if errors.Is(err, errNoSession) {
		t.r.refuse(w, req, http.StatusServiceUnavailable, refusalNoTunnel, ErrorNoTunnel, "")
		return
	}
	if errors.Is(err, errOpensStuck) {
		t.r.refuse(w, req, http.StatusTooManyRequests, refusalLimit, ErrorLimit, "")
		return
	}
	logging.WarnContext(req.Context(), logPrefix+" Request through the preview tunnel failed", "daemonID", t.daemonID, "error", err)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusBadGateway)
	_, _ = w.Write([]byte("the preview tunnel to this machine failed mid-request; reload to try again\n"))
}

// heardRecently reports whether anything, a keepalive included, has arrived
// from the machine within silentAfter.
func (t *Tunnel) heardRecently() bool {
	return time.Since(time.Unix(0, t.heard.at.Load())) < silentAfter
}

// heardConn records when the machine's end was last heard from.
type heardConn struct {
	net.Conn
	at atomic.Int64 // unix nanoseconds
}

func (c *heardConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.at.Store(time.Now().UnixNano())
	}
	return n, err
}

// meteredConn is one yamux stream, counted and held to the machine's
// bandwidth.
type meteredConn struct {
	net.Conn
	t *Tunnel
	// ctx ends when the connection is closed or the tunnel ends. A Read or
	// Write waiting for bandwidth waits on it: closing the stream does not
	// interrupt a wait, and the proxy ends a connection (its maximum age, a
	// client that left) by closing it.
	ctx    context.Context
	cancel context.CancelFunc
}

func (c *meteredConn) Close() error {
	c.cancel()
	return c.Conn.Close()
}

func (c *meteredConn) Read(p []byte) (int, error) {
	if burst := c.t.fromMach.Burst(); len(p) > burst {
		p = p[:burst]
	}
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.t.bytesFrom.Add(int64(n))
		c.t.r.meters.bytes(c.t.ctx, directionFromMachine, n)
		if werr := c.t.fromMach.WaitN(c.ctx, n); werr != nil && err == nil {
			err = werr
		}
	}
	return n, err
}

func (c *meteredConn) Write(p []byte) (int, error) {
	written := 0
	burst := c.t.toMachine.Burst()
	for written < len(p) {
		chunk := p[written:min(written+burst, len(p))]
		if err := c.t.toMachine.WaitN(c.ctx, len(chunk)); err != nil {
			return written, err
		}
		n, err := c.Conn.Write(chunk)
		written += n
		if n > 0 {
			c.t.bytesTo.Add(int64(n))
			c.t.r.meters.bytes(c.t.ctx, directionToMachine, n)
		}
		if err != nil {
			return written, err
		}
	}
	return written, nil
}
