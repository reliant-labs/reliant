// Copyright (c) 2026 Reliant Labs
package daemonruntime

// Preview tunnel: preview links for a self-hosted machine.
//
// A cloud machine's preview links reach its pod's forwarder on :9191
// (preview_forwarder.go). A machine on someone's desk has no address the
// platform can dial, so its daemon dials out instead: once its tool stream is
// registered it opens ToolsDaemonService ConnectPreviewTunnel, a stream of
// its own, and serves the same forwarder on it. The gateway sends the
// machine's preview requests down the tunnel as yamux streams, one per HTTP
// connection (internal/previewtunnel has the gateway's side).
//
// The tunnel is apart from the tool session in every way that matters: its
// own stream on its own HTTP/2 connection, so a large download never queues
// a tool call; nothing about it ends, slows or fails the tool session; and a
// gateway that has no tunnel (an older one answers Unimplemented) costs one
// log line and a slow retry.
//
// The machine's owner can turn it off (DaemonConfig no_preview_tunnel), and
// the server cannot turn it back on. The forwarder reaches only this
// machine's loopback, and refuses every port the daemon or its helpers listen
// on (machineReservedPort).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/hashicorp/yamux"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/auth/oauthcallback"
	"github.com/reliant-labs/reliant/internal/auth/oauthhelper"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/ownports"
	"github.com/reliant-labs/reliant/internal/previewtunnel"
	"github.com/reliant-labs/reliant/internal/streamconn"
)

const previewTunnelLogPrefix = "[🔎 PreviewTunnel]"

// The tunnel's reconnect waits.
const (
	// previewTunnelMinDelay and previewTunnelMaxDelay bound the backoff after
	// a failed open or a session that ended.
	previewTunnelMinDelay = time.Second
	previewTunnelMaxDelay = time.Minute
	// previewTunnelOldGatewayDelay is the wait after a gateway answered
	// Unimplemented: it predates tunnels, and will until it is updated.
	previewTunnelOldGatewayDelay = 10 * time.Minute
	// previewTunnelRefusedDelay is the wait after PermissionDenied: the
	// gateway will not carry this daemon's previews on this credential.
	previewTunnelRefusedDelay = 5 * time.Minute
	// previewTunnelAckTimeout bounds the wait for the gateway's ack.
	previewTunnelAckTimeout = 30 * time.Second
	// previewTunnelStableAfter is how long a session must have lasted for
	// its end to restart the backoff.
	previewTunnelStableAfter = 30 * time.Second
)

// PreviewTunnelOptions configures a PreviewTunnel.
type PreviewTunnelOptions struct {
	// Client is the tunnel's own gateway client: a connection apart from
	// the tool session's (NewPreviewTunnelClient). Required.
	Client reliantv1connect.ToolsDaemonServiceClient
	// DaemonID is the daemon's id as its registration returned it; read at
	// every open, so an id the gateway reassigned is followed. Required.
	DaemonID func() string
	// Registered is closed once the tool session has registered; no tunnel
	// opens before it. Nil opens at once.
	Registered <-chan struct{}
	// Reserved refuses a port as a target; nil is machineReservedPort.
	Reserved func(port int) bool
	// Links is told when the tunnel opens and ends; nil is this process's.
	Links *previewLinks

	// The waits; zero is the default. Tests shorten them.
	MinDelay, MaxDelay, OldGatewayDelay, RefusedDelay time.Duration
}

// PreviewTunnel keeps a self-hosted machine's preview tunnel open.
type PreviewTunnel struct {
	opts      PreviewTunnelOptions
	forwarder *PreviewForwarder
}

// NewPreviewTunnelClient is the gateway client a PreviewTunnel dials with,
// over its own HTTP client (its own connection: the tool session's never
// carries preview bytes). It asks for no compression: the frames are mostly
// already-compressed assets, and gzip would cost CPU on both ends for
// nothing.
func NewPreviewTunnelClient(httpClient connect.HTTPClient, gatewayURL string) reliantv1connect.ToolsDaemonServiceClient {
	return reliantv1connect.NewToolsDaemonServiceClient(httpClient, gatewayURL,
		connect.WithGRPC(), connect.WithAcceptCompression("gzip", nil, nil))
}

// NewPreviewTunnel returns an unstarted tunnel; Run keeps it open.
func NewPreviewTunnel(opts PreviewTunnelOptions) *PreviewTunnel {
	if opts.Reserved == nil {
		opts.Reserved = machineReservedPort
	}
	if opts.Links == nil {
		opts.Links = machinePreviews
	}
	opts.MinDelay = cmpOr(opts.MinDelay, previewTunnelMinDelay)
	opts.MaxDelay = cmpOr(opts.MaxDelay, previewTunnelMaxDelay)
	opts.OldGatewayDelay = cmpOr(opts.OldGatewayDelay, previewTunnelOldGatewayDelay)
	opts.RefusedDelay = cmpOr(opts.RefusedDelay, previewTunnelRefusedDelay)
	return &PreviewTunnel{opts: opts, forwarder: NewMachinePreviewForwarder(opts.Reserved)}
}

// sleepCtx waits d, or until ctx ends; it reports whether d elapsed.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func cmpOr(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// machineReservedPort refuses, on a self-hosted machine, every port this
// daemon process listens on (internal/ownports: its OAuth helper, a
// provider's OAuth callback, a server-mode RPC port), and the fixed ports
// its helpers use even when another reliant process holds them: the OAuth
// helper's and the Codex sign-in callback's.
func machineReservedPort(port int) bool {
	switch port {
	case oauthhelper.DefaultPort, oauthcallback.CodexCallbackPort:
		return true
	}
	return ownports.Held(port)
}

// Run keeps the tunnel open until ctx ends, then closes every session and
// returns once nothing it started is still running. It never returns early:
// a gateway that refuses tunnels is asked again, slowly.
func (p *PreviewTunnel) Run(ctx context.Context) {
	if p.opts.Registered != nil {
		select {
		case <-p.opts.Registered:
		case <-ctx.Done():
			return
		}
	}
	var sessions sync.WaitGroup
	defer sessions.Wait()

	delay := p.opts.MinDelay
	saidOld := false
	for ctx.Err() == nil {
		daemonID := p.opts.DaemonID()
		s, err := p.open(ctx, daemonID)
		if err != nil {
			wait := delay
			switch connect.CodeOf(err) {
			case connect.CodeUnimplemented:
				if !saidOld {
					logging.InfoContext(ctx, previewTunnelLogPrefix+" The gateway carries no preview tunnels (an older gateway); preview links do not reach this machine until it is updated",
						"retryIn", p.opts.OldGatewayDelay.String())
					saidOld = true
				}
				wait = p.opts.OldGatewayDelay
			case connect.CodePermissionDenied:
				logging.WarnContext(ctx, previewTunnelLogPrefix+" The gateway refused this machine's preview tunnel",
					"daemonID", daemonID, "error", err, "retryIn", p.opts.RefusedDelay.String())
				wait = p.opts.RefusedDelay
			default:
				if ctx.Err() == nil {
					logging.DebugContext(ctx, previewTunnelLogPrefix+" Could not open the preview tunnel", "error", err, "retryIn", wait.String())
				}
				delay = min(delay*2, p.opts.MaxDelay)
			}
			if !sleepCtx(ctx, wait) {
				return
			}
			continue
		}
		saidOld = false
		if s.urlTemplate == "" {
			logging.InfoContext(ctx, previewTunnelLogPrefix+" Preview tunnel open, but the gateway named no preview URL: no preview links are offered for this machine", "daemonID", daemonID)
		} else {
			logging.InfoContext(ctx, previewTunnelLogPrefix+" Preview tunnel open: preview links reach this machine's local servers", "daemonID", daemonID)
		}
		p.opts.Links.opened(s, s.urlTemplate)
		sessions.Add(1)
		go func() {
			defer sessions.Done()
			defer p.opts.Links.ended(s)
			s.serve(ctx, p.forwarder)
		}()

		select {
		case <-s.goAway:
			// Make before break: the draining replica keeps serving what is
			// in flight on the old session while the next opens elsewhere.
			logging.InfoContext(ctx, previewTunnelLogPrefix+" The gateway is draining; moving the preview tunnel")
			delay = p.opts.MinDelay
			continue
		case <-s.done:
		case <-ctx.Done():
			return
		}
		if time.Since(s.opened) >= previewTunnelStableAfter {
			delay = p.opts.MinDelay
		}
		logging.InfoContext(ctx, previewTunnelLogPrefix+" Preview tunnel closed; reopening", "error", s.err(), "retryIn", delay.String())
		if !sleepCtx(ctx, delay) {
			return
		}
		delay = min(delay*2, p.opts.MaxDelay)
	}
}

// tunnelSession is one open tunnel.
type tunnelSession struct {
	conn    *streamconn.Conn
	session *yamux.Session
	goAway  <-chan struct{}
	// urlTemplate is the gateway's PreviewTunnelAck.url_template.
	urlTemplate string
	// done is closed when the session has ended.
	done   chan struct{}
	opened time.Time
}

// open opens a tunnel for daemonID: the open frame, the gateway's ack, then
// a yamux session whose server is this end.
func (p *PreviewTunnel) open(ctx context.Context, daemonID string) (*tunnelSession, error) {
	if daemonID == "" {
		return nil, errors.New("no daemon id yet")
	}
	sctx, cancel := context.WithCancel(ctx)
	stream := p.opts.Client.ConnectPreviewTunnel(sctx)
	fail := func(err error) (*tunnelSession, error) {
		cancel()
		_ = stream.CloseResponse()
		return nil, err
	}
	err := stream.Send(&reliantv1.PreviewTunnelFrame{Frame: &reliantv1.PreviewTunnelFrame_Open{
		Open: &reliantv1.PreviewTunnelOpen{DaemonId: daemonID},
	}})
	if err != nil && !errors.Is(err, io.EOF) {
		return fail(err)
	}
	// A Send that hit io.EOF means the gateway already ended the stream;
	// Receive returns why.
	ackTimer := time.AfterFunc(previewTunnelAckTimeout, cancel)
	msg, err := stream.Receive()
	stopped := ackTimer.Stop()
	if err != nil {
		if !stopped {
			err = fmt.Errorf("no answer from the gateway within %s: %w", previewTunnelAckTimeout, err)
		}
		return fail(err)
	}
	if !stopped {
		return fail(fmt.Errorf("no answer from the gateway within %s", previewTunnelAckTimeout))
	}
	if msg.GetAck() == nil {
		return fail(fmt.Errorf("the gateway answered the tunnel's open with %T, not an ack", msg.GetFrame()))
	}
	conn := previewtunnel.ClientConn(stream, cancel)
	watched, goAway := previewtunnel.WatchGoAway(conn)
	session, err := yamux.Server(watched, previewtunnel.YamuxConfig())
	if err != nil {
		_ = conn.Close()
		conn.Wait()
		return nil, err
	}
	return &tunnelSession{conn: conn, session: session, goAway: goAway, urlTemplate: msg.GetAck().GetUrlTemplate(), done: make(chan struct{}), opened: time.Now()}, nil
}

// serve serves the forwarder on the session until it ends (or ctx does),
// then lets go of the stream.
func (s *tunnelSession) serve(ctx context.Context, f *PreviewForwarder) {
	defer close(s.done)
	if err := f.Serve(ctx, s.session); err != nil && ctx.Err() == nil && !s.session.IsClosed() {
		logging.DebugContext(ctx, previewTunnelLogPrefix+" Forwarder stopped serving the tunnel", "error", err)
	}
	_ = s.session.Close()
	_ = s.conn.Close()
	s.conn.Wait()
}

// err is why the session's stream ended, as the gateway said it.
func (s *tunnelSession) err() error { return s.conn.Err() }

// previewTunnelHost reports whether this daemon is one that opens a preview
// tunnel: a self-hosted machine. A cloud machine (managed, or a pod with a
// frontend port) has its pod forwarder, and a server-mode daemon is dialed
// by the gateway.
func previewTunnelHost(opts StartOptions) bool {
	return !opts.Host.Managed() && opts.Host.FrontendPort == 0 && !opts.BootstrapConfig.ServerMode
}

// registeredSignal is closed once, at the daemon's first registration. Its
// zero value is ready to use.
type registeredSignal struct {
	mu    sync.Mutex
	ch    chan struct{}
	fired bool
}

func (r *registeredSignal) init() {
	if r.ch == nil {
		r.ch = make(chan struct{})
	}
}

// wait is closed once fire has been called.
func (r *registeredSignal) wait() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.init()
	return r.ch
}

// fire closes wait's channel; later calls do nothing.
func (r *registeredSignal) fire() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.init()
	if !r.fired {
		r.fired = true
		close(r.ch)
	}
}
