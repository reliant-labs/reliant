package serverkit

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestRun_AdminListenerBindFailureFailsBoot(t *testing.T) {
	// Keep the admin socket occupied throughout boot; neither address uses
	// a released free-port reservation.
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	// Only the admin listener's bind lifecycle is needed here, not routes
	// or operator keys: use the same underlying listener as AdminListener.
	adminSocket, err := newListener(ListenerDeps{
		Config: ListenerConfig{Addr: occupied.Addr().String()},
		Routes: &handlerRoutes{handler: http.NotFoundHandler()},
		Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	admin := &AdminListener{l: adminSocket}

	// Bind the real API listener in the constructor seam so the fixture can
	// retain its socket. Run uses that same listener, including its Close on
	// admin bind failure. No global hooks or fixed ports are needed.
	var api net.Listener
	makeListener := func(deps ListenerDeps) (*Listener, error) {
		l, err := newListener(deps)
		if err != nil {
			return nil, err
		}
		if err := l.Listen(context.Background()); err != nil {
			return nil, err
		}
		api = l.ln
		t.Cleanup(func() { _ = api.Close() })
		return l, nil
	}
	err = run(context.Background(), Config{Addr: "127.0.0.1:0"}, Server{
		Handler: http.NotFoundHandler(), AdminListener: admin, Logger: logger,
	}, makeListener)
	if err == nil || !strings.Contains(err.Error(), "admin listener:") || !addrInUse(err) {
		t.Fatalf("Run = %v; want admin listener address-in-use failure", err)
	}
	if api == nil {
		t.Fatal("API listener was never bound")
	}
	// Accept on a closed socket returns net.ErrClosed. A deadline keeps a
	// missing Close from hanging the test, without racing to rebind a port
	// another process could take after cleanup.
	if tcp, ok := api.(*net.TCPListener); ok {
		_ = tcp.SetDeadline(time.Now().Add(time.Second))
	}
	conn, err := api.Accept()
	if conn != nil {
		_ = conn.Close()
	}
	if !errors.Is(err, net.ErrClosed) {
		t.Fatalf("API Accept after boot failure = %v; want net.ErrClosed", err)
	}
}
