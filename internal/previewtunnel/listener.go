// Copyright (c) 2026 Reliant Labs
package previewtunnel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/reliant-labs/reliant/internal/logging"
)

// Listener is the gateway's tunnel listener: plain HTTP/1.1 serving a
// Registry, which workspace-proxy forwards self-hosted machines' preview
// requests to. Cluster-internal: never on a public listener, and every
// request carries a preview grant (grant.go).
//
// Its lifecycle is a supervised node's: Listen binds (Run binds if it has
// not), Run serves until Drain or Close, Drain stops taking connections and
// waits for the requests in flight, Close cuts what is left.
type Listener struct {
	addr    string
	handler http.Handler

	mu  sync.Mutex
	ln  net.Listener
	srv *http.Server
}

// NewListener returns an unbound listener on addr ("host:port") serving h.
func NewListener(addr string, h http.Handler) *Listener {
	return &Listener{addr: addr, handler: h}
}

// Listen binds the address. Idempotent.
func (l *Listener) Listen(context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ln != nil {
		return nil
	}
	ln, err := net.Listen("tcp", l.addr)
	if err != nil {
		return fmt.Errorf("preview tunnel listener: %w", err)
	}
	l.ln = ln
	l.srv = &http.Server{
		Handler: l.handler,
		// Headers only: a preview holds long-lived streams (SSE, HMR
		// WebSockets) open indefinitely.
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          proxyErrorLog,
	}
	return nil
}

// Run serves until Drain or Close, or until ctx ends.
func (l *Listener) Run(ctx context.Context) error {
	if err := l.Listen(ctx); err != nil {
		return err
	}
	l.mu.Lock()
	ln, srv := l.ln, l.srv
	l.mu.Unlock()
	logging.InfoContext(ctx, logPrefix+" Tunnel listener serving", "addr", ln.Addr().String())
	stop := context.AfterFunc(ctx, func() { _ = srv.Close() })
	defer stop()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("preview tunnel listener: %w", err)
	}
	return nil
}

// Drain stops accepting and waits, until ctx's deadline, for the requests in
// flight. A WebSocket is not waited for: it ends with its tunnel.
func (l *Listener) Drain(ctx context.Context) error {
	srv := l.server()
	if srv == nil {
		return nil
	}
	if err := srv.Shutdown(ctx); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return nil
}

// Close ends every connection still open.
func (l *Listener) Close(context.Context) error {
	srv := l.server()
	if srv == nil {
		return nil
	}
	return srv.Close()
}

// Ready reports whether the listener is bound.
func (l *Listener) Ready(context.Context) error {
	if l.Addr() == nil {
		return errors.New("preview tunnel listener is not bound yet")
	}
	return nil
}

// Addr is the bound address; nil before Listen.
func (l *Listener) Addr() net.Addr {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ln == nil {
		return nil
	}
	return l.ln.Addr()
}

func (l *Listener) server() *http.Server {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.srv
}

// ResolveEndpoint is the "<host>:<port>" a replica answers tunnel lookups
// with. advertise (GatewayConfig preview_tunnel_advertise_addr), when set, is
// used verbatim: a complete host:port, whose host may be a name and whose
// port may differ from the one the listener binds (a NodePort in dev). One
// with no port is an error, never a silently wrong endpoint. Unset, it is
// this host's own non-loopback address — a pod's IP — and port, IPv4
// preferred; "" when the host has no such address.
func ResolveEndpoint(advertise string, port int) (string, error) {
	if advertise != "" {
		host, p, err := net.SplitHostPort(advertise)
		if err != nil || host == "" || p == "" {
			return "", fmt.Errorf("PREVIEW_TUNNEL_ADVERTISE_ADDR %q must be a complete host:port", advertise)
		}
		return advertise, nil
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		logging.Warn(logPrefix+" Could not list this host's addresses for the tunnel endpoint", "error", err)
		return "", nil
	}
	return endpointFrom(addrs, port), nil
}

func endpointFrom(addrs []net.Addr, port int) string {
	var v6 net.IP
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip := ipnet.IP
		if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || ip.IsMulticast() {
			continue
		}
		if ip.To4() != nil {
			return net.JoinHostPort(ip.String(), strconv.Itoa(port))
		}
		if v6 == nil {
			v6 = ip
		}
	}
	if v6 != nil {
		return net.JoinHostPort(v6.String(), strconv.Itoa(port))
	}
	return ""
}
