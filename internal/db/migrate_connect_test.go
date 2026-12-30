// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"
	"io"
	"net"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// testProxy listens in front of the database at dsn. It hangs up on the first
// drop connections, as a proxy that is not ready does. cut ends the ones it
// carries and takes no more, as a client that was killed: the driver would
// otherwise connect again to cancel the statement it lost.
type testProxy struct {
	dsn  string
	seen atomic.Int32
	ln   net.Listener

	mu    sync.Mutex
	conns []net.Conn
}

func newTestProxy(t *testing.T, dsn string, drop int32) *testProxy {
	t.Helper()
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	target := u.Host
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	u.Host = ln.Addr().String()
	p := &testProxy{dsn: u.String(), ln: ln}
	t.Cleanup(p.cut)

	go func() {
		for {
			client, err := ln.Accept()
			if err != nil {
				return
			}
			if p.seen.Add(1) <= drop {
				_ = client.Close()
				continue
			}
			server, err := net.Dial("tcp", target)
			if err != nil {
				_ = client.Close()
				continue
			}
			p.mu.Lock()
			p.conns = append(p.conns, client, server)
			p.mu.Unlock()
			go func() { _, _ = io.Copy(server, client); _ = server.Close() }()
			go func() { _, _ = io.Copy(client, server); _ = client.Close() }()
		}
	}()
	return p
}

func (p *testProxy) cut() {
	_ = p.ln.Close()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.conns {
		_ = c.Close()
	}
}

func TestWaitForConnection(t *testing.T) {
	t.Parallel()
	_, dsn, cleanup := newTestDatabase(t)
	t.Cleanup(cleanup)
	ctx := context.Background()

	t.Run("a database that answers later is waited for", func(t *testing.T) {
		t.Parallel()
		late := newTestProxy(t, dsn, 1)
		require.NoError(t, WaitForConnection(ctx, late.dsn, time.Minute))
		require.Greater(t, late.seen.Load(), int32(1), "the first connection was dropped, so there was a second")
	})
	t.Run("one that never answers fails with the last refusal", func(t *testing.T) {
		t.Parallel()
		never := newTestProxy(t, dsn, 1<<30)
		err := WaitForConnection(ctx, never.dsn, 1500*time.Millisecond)
		require.ErrorContains(t, err, "no connection to the database within 1.5s: ")
		require.Positive(t, never.seen.Load())
	})
	t.Run("a cancelled run stops waiting", func(t *testing.T) {
		t.Parallel()
		never := newTestProxy(t, dsn, 1<<30)
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		require.ErrorIs(t, WaitForConnection(cancelled, never.dsn, time.Hour), context.Canceled)
	})
}
