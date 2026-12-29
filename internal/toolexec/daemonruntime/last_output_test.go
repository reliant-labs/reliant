// Copyright (c) 2026 Reliant Labs
//go:build linux

package daemonruntime

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/terminal"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonstate"
)

// slowGateway subscribes to one terminal. While slow is held it handles
// nothing it reads, and like the real one it drops what it has not handled
// when its stream is cancelled.
type slowGateway struct {
	reliantv1connect.UnimplementedToolsDaemonServiceHandler
	terminal string
	slow     sync.Mutex

	mu  sync.Mutex
	out strings.Builder
}

func (g *slowGateway) output() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.out.String()
}

func (g *slowGateway) ConnectDaemon(ctx context.Context, stream *connect.BidiStream[reliantv1.DaemonMessage, reliantv1.ServerMessage]) error {
	if _, err := stream.Receive(); err != nil {
		return err
	}
	for _, msg := range []*reliantv1.ServerMessage{
		{Message: &reliantv1.ServerMessage_RegistrationAck{RegistrationAck: &reliantv1.RegistrationAck{Accepted: true, DaemonId: "daemon-1"}}},
		{Message: &reliantv1.ServerMessage_TerminalOutputSubscribe{TerminalOutputSubscribe: &reliantv1.TerminalOutputSubscribeMessage{SessionId: g.terminal}}},
	} {
		if err := stream.Send(msg); err != nil {
			return err
		}
	}
	for {
		msg, err := stream.Receive()
		g.slow.Lock()
		g.slow.Unlock() //nolint:staticcheck // waits while the test holds it
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		g.mu.Lock()
		g.out.Write(msg.GetTerminalOutput().GetData())
		g.mu.Unlock()
	}
}

// dialSlowGateway runs a daemon with one terminal against a slowGateway.
func dialSlowGateway(t *testing.T) (*slowGateway, *daemonClient, *runningDaemon) {
	t.Helper()
	t.Setenv("SHELL", "/bin/sh")
	useTerminalManager(t) // puts the previous one back
	t.Cleanup(func() {
		keptTerminals.Store(nil)
		hotswap.SetOwner(hotswap.KindTerminal, terminal.NewManager())
	})
	g := &slowGateway{}
	mux := http.NewServeMux()
	mux.Handle(reliantv1connect.NewToolsDaemonServiceHandler(g))
	srv := httptest.NewServer(h2c.NewHandler(mux, &http2.Server{}))
	t.Cleanup(srv.Close)

	dataDir := t.TempDir()
	d := newDaemonClientForTest(t, dataDir, srv.URL)
	tm := terminalManager()
	t.Cleanup(tm.Cleanup)
	session, err := tm.CreateSession(t.TempDir(), "")
	require.NoError(t, err)
	g.terminal = session.ID
	running := startDaemon(t, d)
	d.armUpgrade(running.cancel, "", nil)
	waitForStream(t, dataDir, daemonstate.StreamConnected)
	require.NoError(t, tm.Write(session.ID, []byte("echo one-$((1+1))\n")))
	testkit.Eventually(t, "the first output", func() bool { return strings.Contains(g.output(), "one-2") })
	return g, d, running
}

// Terminal output the daemon has sent, and the gateway has not read when the
// daemon stops for a self-update, is neither lost nor sent twice.
func TestLastOutputBeforeASwapReachesTheGateway(t *testing.T) {
	g, d, running := dialSlowGateway(t)

	g.slow.Lock()
	marker := t.TempDir() + "/printed"
	require.NoError(t, terminalManager().Write(g.terminal, []byte("for i in 1 2 3 4 5; do echo line-$i; sleep 0.05; done; echo last-$((1+1)); : > "+marker+"\n")))
	testkit.Eventually(t, "the program printed", func() bool { return fileIsThere(marker) })
	exited := make(chan struct{})
	go func() { d.exitForSwap(context.Background()); close(exited) }()
	testkit.Eventually(t, "the exit began", func() bool { return !d.session.Load().open() })
	g.slow.Unlock()

	testkit.Receive(t, "the exit", exited)
	testkit.Receive(t, "the daemon's end", running.exited())
	require.ErrorIs(t, running.err, context.Canceled)

	// What the gateway did not get, the next image still has.
	installTerminals(false)
	next := newTestDaemonClient("d", "u")
	stream := connectTerminalStream(t, next)
	stream.subscribe(t, next, g.terminal)
	require.NoError(t, terminalManager().Write(g.terminal, []byte("echo end-$((1+1))\n")))
	sees(t, stream, "end-2")
	got := g.output() + stream.output()
	for _, want := range []string{"\nline-1\r", "line-2\r", "line-3\r", "line-4\r", "line-5\r", "last-2"} {
		require.Equal(t, 1, strings.Count(got, want), "%q in %q", want, got)
	}
}

// A gateway that reads nothing delays the swap by the wait's limit, no more.
func TestASwapDoesNotWaitForASilentGateway(t *testing.T) {
	g, d, running := dialSlowGateway(t)
	d.upgrade.outputWait = 100 * time.Millisecond
	g.slow.Lock()
	defer g.slow.Unlock()
	d.exitForSwap(context.Background())
	require.True(t, d.upgrade.exitRequested())
	testkit.Receive(t, "the daemon's end", running.exited())
	require.ErrorIs(t, running.err, context.Canceled)
}
