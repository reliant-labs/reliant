// Copyright (c) 2026 Reliant Labs

// Package previewtunnel carries a self-hosted machine's preview traffic over
// a stream the machine itself opened, ToolsDaemonService
// ConnectPreviewTunnel: a machine on someone's desk has no address the
// platform can dial.
//
//	browser -> workspace-proxy -> gateway replica :9192 (Registry.ServeHTTP)
//	                                -> tunnel (yamux over the gRPC stream)
//	                                -> daemon -> its own loopback :<port>
//
// The gateway side is a Registry of the tunnels this replica holds, the
// lookup it answers on NATS (daemon.v1.query.<daemonID>.preview-tunnel, so
// workspace-proxy learns which replica holds a machine's tunnel), and the
// HTTP handler workspace-proxy forwards to, which lets a request through
// only with a preview grant for its machine and port (grant.go). The daemon
// side (internal/toolexec/daemonruntime) opens the tunnel and serves its
// preview forwarder on it. This file is what both sides share. The contract with
// workspace-proxy is control-plane's docs/design/byo-preview-tunnel.md.
//
// No contract.go: its one consumer, ToolsDaemonService, declares the seam it
// needs (tools_daemon.PreviewTunnels), and the rest is the gateway's own
// listener and the transport both ends share.
//
//forge:lint-disable-next-line forge-exclude-contract-outbound-io: the package IS the preview tunnel transport: the yamux session over the daemon's stream, the NATS lookup responder and the HTTP listener the gateway bootstrap starts
//forge:exclude-contract: the gateway's preview tunnel transport; ToolsDaemonService consumes it through its own PreviewTunnels interface
package previewtunnel

import (
	"context"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"github.com/hashicorp/yamux"
	"github.com/reliant-labs/forge/pkg/serverkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/streamconn"
)

// The forwarding contract between workspace-proxy and the gateway's tunnel
// listener (HTTP/1.1, `<METHOD> /<userPort>/<path and query>`).
const (
	// HeaderDaemon names the machine whose tunnel the request goes through.
	HeaderDaemon = "X-Reliant-Tunnel-Daemon"
	// HeaderAuthorization carries the request's preview grant, "Bearer
	// <grant>" (grant.go): signed by the control plane for this machine and
	// port. A header of its own, so the user's own Authorization reaches
	// their server untouched.
	HeaderAuthorization = "X-Reliant-Tunnel-Authorization"
	// HeaderError says why the gateway refused a request itself, as
	// opposed to the user's server answering with that status.
	HeaderError = "X-Reliant-Tunnel-Error"

	// ErrorNoTunnel (503): this replica holds no tunnel for the machine.
	// workspace-proxy drops its cached target and may resolve again.
	ErrorNoTunnel = "no-tunnel"
	// ErrorLimit (429): the machine is at its connection cap.
	ErrorLimit = "limit"
	// ErrorGrant (401, 403): the request's preview grant does not let it
	// through (the body names why, as a Grant* reason). workspace-proxy
	// drops the grant it holds for the machine and port; another one comes
	// only with a fresh decision.
	ErrorGrant = "grant"
)

// DefaultPort is the gateway's tunnel listener port (GatewayConfig
// preview_tunnel_port).
const DefaultPort = 9192

// logPrefix marks this package's log lines.
const logPrefix = "[PreviewTunnel]"

// YamuxConfig is the yamux configuration both ends use. Its log goes to
// reliant's logger at debug, never to stderr (yamux's default).
func YamuxConfig() *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = nil
	cfg.Logger = yamuxLogger{}
	// A tunnel whose far end vanished without a word (a laptop that slept,
	// a NAT that dropped the flow) is found by the keepalive.
	cfg.KeepAliveInterval = 15 * time.Second
	// It bounds a ping's answer as well as a write. On a home uplink a ping's
	// answer queues behind megabytes of a page on its way out, so yamux's 10s
	// would end a healthy tunnel in the middle of a large download. A far end
	// that is really gone stops being routed to well before this
	// (Tunnel.heardRecently).
	cfg.ConnectionWriteTimeout = time.Minute
	return cfg
}

// silentAfter is how long a tunnel may go without a byte from its machine
// and still be given requests. A live one is never silent this long: both
// ends ping every KeepAliveInterval, and a busy one has data arriving.
const silentAfter = 30 * time.Second

// yamuxLogger is yamux.Logger over reliant's logger.
type yamuxLogger struct{}

func (yamuxLogger) Print(v ...any) { logging.Debug(logPrefix + " yamux: " + fmt.Sprint(v...)) }
func (yamuxLogger) Printf(format string, v ...any) {
	logging.Debug(logPrefix + " yamux: " + fmt.Sprintf(format, v...))
}
func (yamuxLogger) Println(v ...any) { logging.Debug(logPrefix + " yamux: " + fmt.Sprint(v...)) }

// ServerConn is the gateway's end of an accepted tunnel stream, after the
// open/ack exchange, as a net.Conn. ctx is the handler's: closing the Conn
// aborts the stream's reads (serverkit.AbortReceive), and the handler calls
// Wait before it returns.
func ServerConn(ctx context.Context, stream *connect.BidiStream[reliantv1.PreviewTunnelFrame, reliantv1.PreviewTunnelFrame]) *streamconn.Conn {
	return streamconn.New(serverStream{stream}, streamconn.Options{
		Abort:      func() { serverkit.AbortReceive(ctx) },
		LocalAddr:  streamconn.Addr("gateway"),
		RemoteAddr: streamconn.Addr("daemon"),
	})
}

// ClientConn is the daemon's end of an acknowledged tunnel stream as a
// net.Conn. cancel cancels the context the stream was opened with: closing
// the Conn cancels it and closes the response, which is what ends a
// client-side Receive.
func ClientConn(stream *connect.BidiStreamForClient[reliantv1.PreviewTunnelFrame, reliantv1.PreviewTunnelFrame], cancel context.CancelFunc) *streamconn.Conn {
	return streamconn.New(clientStream{stream}, streamconn.Options{
		Abort: func() {
			cancel()
			_ = stream.CloseResponse()
		},
		LocalAddr:  streamconn.Addr("daemon"),
		RemoteAddr: streamconn.Addr("gateway"),
	})
}

type serverStream struct {
	s *connect.BidiStream[reliantv1.PreviewTunnelFrame, reliantv1.PreviewTunnelFrame]
}

func (s serverStream) Send(data []byte) error { return s.s.Send(dataFrame(data)) }
func (s serverStream) Receive() ([]byte, error) {
	msg, err := s.s.Receive()
	if err != nil {
		return nil, err
	}
	return frameData(msg)
}

type clientStream struct {
	s *connect.BidiStreamForClient[reliantv1.PreviewTunnelFrame, reliantv1.PreviewTunnelFrame]
}

func (s clientStream) Send(data []byte) error { return s.s.Send(dataFrame(data)) }
func (s clientStream) Receive() ([]byte, error) {
	msg, err := s.s.Receive()
	if err != nil {
		return nil, err
	}
	return frameData(msg)
}

func dataFrame(data []byte) *reliantv1.PreviewTunnelFrame {
	return &reliantv1.PreviewTunnelFrame{Frame: &reliantv1.PreviewTunnelFrame_Data{Data: data}}
}

// frameData is a data frame's bytes. Anything else after the open/ack
// exchange breaks the protocol, and ends the tunnel.
func frameData(msg *reliantv1.PreviewTunnelFrame) ([]byte, error) {
	if d, ok := msg.GetFrame().(*reliantv1.PreviewTunnelFrame_Data); ok {
		return d.Data, nil
	}
	return nil, fmt.Errorf("preview tunnel: expected a data frame, got %T", msg.GetFrame())
}
