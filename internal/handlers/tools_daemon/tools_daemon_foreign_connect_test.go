// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	natstest "github.com/nats-io/nats-server/v2/test"
	"github.com/nats-io/nats.go"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/daemonstate"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/pkg/daemonwire"
)

type delayedConnectListener struct {
	entered chan struct{}
	release chan struct{}
}

func (l *delayedConnectListener) OnDaemonConnected(string, string) {
	close(l.entered)
	<-l.release
}
func (*delayedConnectListener) OnDaemonDisconnected(string, string) {}

// B registers first but stalls in a listener. A registers the replacement
// before B publishes: B's publication time must not supersede A's live stream.
func TestDelayedConnectedPublicationKeepsNewerStream(t *testing.T) {
	opts := natstest.DefaultTestOptions
	opts.Port = -1
	srv := natstest.RunServer(&opts)
	t.Cleanup(srv.Shutdown)
	nc, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	events := make(chan *nats.Msg, 2)
	_, err = nc.ChanSubscribe(daemonwire.SubjectWildcard, events)
	require.NoError(t, err)
	require.NoError(t, nc.Flush())

	a, b := newDaemonlessService(t), newDaemonlessService(t)
	b.deps.StatePublisher = daemonstate.NewPublisher(nc)
	listener := &delayedConnectListener{make(chan struct{}), make(chan struct{})}
	b.AddConnectionListener(listener)
	older := newTestConn("user-1", uuid.NewString(), newParkedStream())
	older.connectedAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	holdConn(b, older)
	published := make(chan struct{})
	go func() {
		b.announceConnected(context.Background(), older)
		close(published)
	}()
	testkit.Receive(t, "B's stalled listener", listener.entered)
	newer := newTestConn(older.userID, older.daemonID, newParkedStream())
	newer.connectedAt = older.connectedAt.Add(time.Second)
	holdConn(a, newer)
	close(listener.release)
	testkit.Receive(t, "B's delayed publication", published)
	require.NoError(t, nc.Flush())
	evt, err := daemonwire.UnmarshalEvent(testkit.Receive(t, "B's connected event", events).Data)
	require.NoError(t, err)
	require.True(t, evt.At.After(newer.connectedAt))
	require.NotNil(t, evt.RegisteredAt)
	require.Equal(t, older.connectedAt, *evt.RegisteredAt)
	require.False(t, a.DropStreamSupersededElsewhere(evt.DaemonID, evt.UserID, *evt.RegisteredAt))
	require.Nil(t, newer.closedReason())
	_, _, held := a.DaemonStatus(newer.daemonID)
	require.True(t, held)
}

// A daemon that registered a newer stream on another replica has given up on
// the one held here: it is closed at once, unroutable here, and its handler
// returns a status the daemon would redial on, not the fatal Aborted that
// tells a second process sharing the id to stop.
func TestDropStreamSupersededElsewhereClosesTheOlderStream(t *testing.T) {
	svc := newDaemonlessService(t)
	stale := newTestConn("user-1", uuid.NewString(), newParkedStream())
	other := newTestConn("user-1", uuid.NewString(), newParkedStream())
	holdConn(svc, stale)
	holdConn(svc, other)

	handlerErr := make(chan error, 1)
	go func() { handlerErr <- svc.handleIncoming(context.Background(), stale) }()

	require.True(t, svc.DropStreamSupersededElsewhere(stale.daemonID, "user-1", stale.connectedAt.Add(time.Second)))

	select {
	case err := <-handlerErr:
		require.Equal(t, connect.CodeUnavailable, svcerr.Code(err), "got %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("the stale stream's handler did not return")
	}
	select {
	case <-stale.done:
	default:
		t.Fatal("waiters on the stale stream were not released")
	}
	_, _, held := svc.DaemonStatus(stale.daemonID)
	require.False(t, held, "the stale stream is unroutable at once")
	_, _, held = svc.DaemonStatus(other.daemonID)
	require.True(t, held, "an unrelated daemon stays connected")
	require.False(t, svc.DropStreamSupersededElsewhere(stale.daemonID, "user-1", time.Now().Add(time.Hour)),
		"a repeat finds nothing left to close")
}

// Each case is a stream the event must not close.
func TestDropStreamSupersededElsewhereKeeps(t *testing.T) {
	cases := map[string]struct {
		prepare func(*daemonConnection)
		userID  string
		at      func(*daemonConnection) time.Time
	}{
		// The other replica's connect is older than this stream: the
		// daemon has since moved here.
		"a stream newer than the event": {
			at: func(c *daemonConnection) time.Time { return c.connectedAt.Add(-time.Second) },
		},
		"a stream exactly as old as the event": {
			at: func(c *daemonConnection) time.Time { return c.connectedAt },
		},
		// Make before break: the daemon keeps a draining replica's stream
		// open until its work is handed over.
		"a stream told this replica is draining": {
			prepare: func(c *daemonConnection) { c.drainNoticeSent.Store(true) },
		},
		"an outbound stream": {
			prepare: func(c *daemonConnection) { c.attachSource = db.DaemonAttachmentSourceOutbound },
		},
		"another user's stream": {userID: "user-2"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			svc := newDaemonlessService(t)
			conn := newTestConn("user-1", uuid.NewString(), newParkedStream())
			if tc.prepare != nil {
				tc.prepare(conn)
			}
			holdConn(svc, conn)
			userID := tc.userID
			if userID == "" {
				userID = "user-1"
			}
			at := conn.connectedAt.Add(time.Second)
			if tc.at != nil {
				at = tc.at(conn)
			}

			require.False(t, svc.DropStreamSupersededElsewhere(conn.daemonID, userID, at))
			require.Nil(t, conn.closedReason())
			_, _, held := svc.DaemonStatus(conn.daemonID)
			require.True(t, held)
		})
	}
}

func TestDropStreamSupersededElsewhereUnknownDaemonIsANoOp(t *testing.T) {
	svc := newDaemonlessService(t)
	require.False(t, svc.DropStreamSupersededElsewhere(uuid.NewString(), "user-1", time.Now()))
	require.False(t, svc.DropStreamSupersededElsewhere("", "user-1", time.Now()))
}
