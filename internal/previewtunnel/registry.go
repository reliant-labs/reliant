// Copyright (c) 2026 Reliant Labs
package previewtunnel

import (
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

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/daemonquery"
	"github.com/reliant-labs/reliant/internal/logging"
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
)

// Config configures a Registry.
type Config struct {
	// Endpoint is the "<host>:<port>" this replica answers lookups with:
	// where workspace-proxy reaches its tunnel listener (ResolveEndpoint).
	// Empty answers no lookups, so no request is ever routed here.
	Endpoint string
	// InternalSecret verifies workspace-proxy's internal-service token
	// (auth.ValidInternalServiceBearer). Empty refuses every request.
	InternalSecret string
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
	nc     *nats.Conn
	meters *meters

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
func NewRegistry(cfg Config, nc *nats.Conn) *Registry {
	if cfg.MaxConnections <= 0 {
		cfg.MaxConnections = DefaultMaxConnections
	}
	if cfg.MaxBytesPerSecond <= 0 {
		cfg.MaxBytesPerSecond = DefaultMaxBytesPerSecond
	}
	if cfg.InternalSecret == "" {
		logging.Warn(logPrefix + " No internal-service secret (INTERNAL_SERVICE_SECRET): the tunnel listener refuses every request")
	}
	if cfg.Endpoint == "" {
		logging.Warn(logPrefix + " No tunnel endpoint to advertise: this replica answers no preview tunnel lookups")
	}
	return &Registry{
		cfg:    cfg,
		nc:     nc,
		meters: newMeters(cfg.MeterProvider),
		routes: make(map[string]*Tunnel),
		live:   make(map[*Tunnel]struct{}),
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

	// Subscribed before the older tunnel lets go, so the lookup is answered
	// throughout.
	t.subscribe()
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
	if r.routes[t.daemonID] == t {
		delete(r.routes, t.daemonID)
	}
	sub := t.sub
	t.sub = nil
	r.mu.Unlock()
	if sub != nil {
		_ = sub.Unsubscribe()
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
// headers, sent through the machine's tunnel. The internal token is checked
// before anything else, and both tunnel headers are removed before the
// request goes on.
func (r *Registry) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if !auth.ValidInternalServiceBearer(req.Header.Get(HeaderAuthorization), r.cfg.InternalSecret) {
		r.refuse(w, req, http.StatusUnauthorized, refusalUnauthorized, "")
		return
	}
	daemonID := strings.TrimSpace(req.Header.Get(HeaderDaemon))
	req.Header.Del(HeaderAuthorization)
	req.Header.Del(HeaderDaemon)
	if daemonID == "" {
		r.refuse(w, req, http.StatusBadRequest, refusalBadRequest, "")
		return
	}
	t := r.route(daemonID)
	if t == nil || !t.heardRecently() {
		r.refuse(w, req, http.StatusServiceUnavailable, refusalNoTunnel, ErrorNoTunnel)
		return
	}
	switch t.acquire() {
	case acquireClosed:
		r.refuse(w, req, http.StatusServiceUnavailable, refusalNoTunnel, ErrorNoTunnel)
		return
	case acquireAtCap:
		r.refuse(w, req, http.StatusTooManyRequests, refusalLimit, ErrorLimit)
		return
	}
	defer t.release()
	r.meters.requests.Add(req.Context(), 1)
	t.requests.Add(1)
	t.proxy.ServeHTTP(w, req)
}

func (r *Registry) refuse(w http.ResponseWriter, req *http.Request, status int, reason refusal, tunnelError string) {
	r.meters.refuse(req.Context(), reason)
	if tunnelError != "" {
		w.Header().Set(HeaderError, tunnelError)
	}
	http.Error(w, string(reason), status)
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

	// sub is the lookup subscription, under r.mu.
	sub *nats.Subscription

	mu       sync.Mutex
	active   int
	draining bool
	closed   bool
	err      error
	done     chan struct{}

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

// subscribe answers the daemon's lookup while the tunnel is its route here.
func (t *Tunnel) subscribe() {
	r := t.r
	if r.nc == nil || r.cfg.Endpoint == "" {
		return
	}
	payload, err := json.Marshal(daemonquery.PreviewTunnelEndpoint{Endpoint: r.cfg.Endpoint})
	if err != nil {
		logging.Warn(logPrefix+" Could not encode the tunnel endpoint", "error", err)
		return
	}
	subject := daemonquery.SubjectPreviewTunnel(t.daemonID)
	sub, err := r.nc.Subscribe(subject, func(msg *nats.Msg) {
		// A tunnel that has drained or been replaced since the request
		// arrived stays silent: the caller times out, or hears the new one.
		// So does one whose machine has gone quiet: a laptop that changed
		// networks may already hold a tunnel on another replica, and the
		// first answer wins.
		if msg.Reply == "" || r.route(t.daemonID) != t || !t.heardRecently() {
			return
		}
		if err := msg.Respond(payload); err != nil {
			logging.Debug(logPrefix+" Could not answer a tunnel lookup", "daemonID", t.daemonID, "error", err)
		}
	})
	if err != nil {
		logging.Warn(logPrefix+" Could not subscribe to the tunnel lookup; workspace-proxy will not find this tunnel",
			"daemonID", t.daemonID, "subject", subject, "error", err)
		return
	}
	r.mu.Lock()
	if r.routes[t.daemonID] != t {
		// Drained or replaced while subscribing.
		r.mu.Unlock()
		_ = sub.Unsubscribe()
		return
	}
	t.sub = sub
	r.mu.Unlock()
}

// errNoSession is a dial on a tunnel whose session has ended.
var errNoSession = errors.New("preview tunnel session is gone")

// dial opens one yamux stream: one HTTP connection to the daemon's
// forwarder.
func (t *Tunnel) dial(context.Context, string, string) (net.Conn, error) {
	stream, err := t.session.Open()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errNoSession, err)
	}
	return &meteredConn{Conn: stream, t: t}, nil
}

func (t *Tunnel) proxyError(w http.ResponseWriter, req *http.Request, err error) {
	// Judged by the request's own context, not the error: a tunnel that closed
	// while the request waited for bandwidth is context.Canceled too, and
	// returning without an answer there would send the client an empty 200.
	if req.Context().Err() != nil {
		return // the client left
	}
	if errors.Is(err, errNoSession) {
		t.r.refuse(w, req, http.StatusServiceUnavailable, refusalNoTunnel, ErrorNoTunnel)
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
}

func (c *meteredConn) Read(p []byte) (int, error) {
	if burst := c.t.fromMach.Burst(); len(p) > burst {
		p = p[:burst]
	}
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.t.bytesFrom.Add(int64(n))
		c.t.r.meters.bytes(c.t.ctx, directionFromMachine, n)
		if werr := c.t.fromMach.WaitN(c.t.ctx, n); werr != nil && err == nil {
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
		if err := c.t.toMachine.WaitN(c.t.ctx, len(chunk)); err != nil {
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
