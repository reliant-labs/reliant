// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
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

func TestWaitForConnectionExpiration(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"after retry timer", "during ping", "wrapped driver error", "at the deadline"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				refusal := errors.New("connection refused")
				wrapped := fmt.Errorf("failed to connect: %w", context.DeadlineExceeded)
				attempts := 0
				err := waitForConnection(context.Background(), 3*time.Second, func(ctx context.Context) error {
					attempts++
					if attempts == 1 {
						return refusal
					}
					if scenario == "at the deadline" {
						// The dial's own timer, which may fire before the context's.
						deadline, _ := ctx.Deadline()
						time.Sleep(time.Until(deadline))
						return wrapped
					}
					// Expiration after the pre-attempt check must not erase the refusal.
					<-ctx.Done()
					if scenario == "wrapped driver error" {
						return wrapped
					}
					return ctx.Err()
				}, func(ctx context.Context, delay time.Duration) {
					<-time.After(delay)
					if scenario == "after retry timer" {
						// The retry timer fired, but the caller resumes only after expiry.
						<-ctx.Done()
					}
				})
				require.ErrorContains(t, err, "no connection to the database within 3s: ")
				require.ErrorIs(t, err, refusal, "the attempt cut off at expiry does not replace the refusal")
				if scenario == "after retry timer" {
					require.Equal(t, 1, attempts, "do not ping with an expired overall context")
				} else {
					require.Equal(t, 2, attempts)
				}
			})
		})
	}
}

func TestWaitForConnectionOnlyErrorAtExpiry(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		wrapped := fmt.Errorf("failed to receive message: %w", context.DeadlineExceeded)
		attempts := 0
		err := waitForConnection(context.Background(), 3*time.Second, func(ctx context.Context) error {
			attempts++
			<-ctx.Done()
			return wrapped
		}, waitConnectionRetry)
		require.ErrorContains(t, err, "no connection to the database within 3s: ")
		require.ErrorIs(t, err, wrapped, "with no refusal before it, the cut-off attempt is shown")
		require.Equal(t, 1, attempts)
	})
}

func TestWaitForConnectionRetriesInTheLastInterval(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		err := waitForConnection(context.Background(), 800*time.Millisecond, func(context.Context) error {
			attempts++
			if attempts == 1 {
				return errors.New("connection refused")
			}
			return nil
		}, waitConnectionRetry)
		require.NoError(t, err, "retry even when less than one retry interval remains")
		require.Equal(t, 2, attempts)
	})
}

func TestWaitForConnectionStalledHandshake(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	accepted := make(chan struct{})
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		close(accepted)
		// Accept TCP and consume the startup packet, but never answer it.
		_, _ = io.Copy(io.Discard, conn)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	err = WaitForConnection(ctx, "postgres://test:test@"+ln.Addr().String()+"/test?sslmode=disable", 100*time.Millisecond)
	elapsed := time.Since(start)
	require.ErrorContains(t, err, "no connection to the database within 100ms: ")
	require.ErrorContains(t, err, "failed to connect")
	// forge:lint-disable-next-line forge-test-wall-clock-bound: tests the 100ms overall deadline against a stalled handshake, not ordinary operation speed; allows ten times the budget.
	require.Less(t, elapsed, time.Second, "the wait budget must cap a stalled handshake")
	select {
	case <-accepted:
	default:
		t.Fatal("no connection reached the stalled server")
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
		require.ErrorContains(t, err, "failed to connect", "preserve the connection refusal, not just the wait context error")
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
