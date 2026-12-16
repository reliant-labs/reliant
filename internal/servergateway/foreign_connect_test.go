// Copyright (c) 2026 Reliant Labs

package servergateway

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	natstest "github.com/nats-io/nats-server/v2/test"
	"github.com/nats-io/nats.go"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/daemonstate"
	"github.com/reliant-labs/reliant/pkg/daemonwire"
)

type droppedStream struct {
	daemonID, userID string
	at               time.Time
}

type recordingDropper struct {
	mu   sync.Mutex
	got  []droppedStream
	hits chan struct{}
}

func (r *recordingDropper) DropStreamSupersededElsewhere(daemonID, userID string, at time.Time) bool {
	r.mu.Lock()
	r.got = append(r.got, droppedStream{daemonID, userID, at})
	r.mu.Unlock()
	r.hits <- struct{}{}
	return true
}

func (r *recordingDropper) calls() []droppedStream {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]droppedStream(nil), r.got...)
}

func connectTestNATS(t *testing.T) *nats.Conn {
	t.Helper()
	opts := natstest.DefaultTestOptions
	opts.Port = -1
	srv := natstest.RunServer(&opts)
	t.Cleanup(srv.Shutdown)
	nc, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	return nc
}

// Another replica's connect reaches the dropper with the daemon, its owner
// and when it connected; this replica's own connects, and every other event
// type, do not.
func TestForeignConnectSubscriberActsOnlyOnAnotherReplicasConnect(t *testing.T) {
	nc := connectTestNATS(t)
	here := daemonstate.NewPublisher(nc)
	elsewhere := daemonstate.NewPublisher(nc)
	require.NotEqual(t, here.Replica(), elsewhere.Replica())

	dropper := &recordingDropper{hits: make(chan struct{}, 8)}
	sub := NewForeignConnectSubscriber(dropper, here.Replica())
	require.NoError(t, sub.Start(nc))
	t.Cleanup(sub.Stop)
	require.NoError(t, nc.Flush())

	ctx := context.Background()
	registeredAt := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	here.ConnectedStream(ctx, "d-own", "u-1", "local", daemonwire.Build{}, registeredAt)
	elsewhere.Activity(ctx, "d-moved", "u-1", "local", "tool call shell")
	elsewhere.Disconnected(ctx, "d-moved", "u-1", "local")
	elsewhere.ConnectedStream(ctx, "d-moved", "u-1", "local", daemonwire.Build{}, registeredAt)
	require.NoError(t, nc.Flush())

	// One subscription handles its messages in publish order, so the own
	// connect published first was handled (and ignored) before this one.
	testkit.Receive(t, "the other replica's connect", dropper.hits)
	calls := dropper.calls()
	require.Len(t, calls, 1)
	require.Equal(t, "d-moved", calls[0].daemonID)
	require.Equal(t, "u-1", calls[0].userID)
	require.Equal(t, registeredAt, calls[0].at, "registration time, not publication time, orders streams")
}

// An older publisher cannot establish stream order, regardless of Replica.
func TestForeignConnectSubscriberIgnoresUnorderedConnects(t *testing.T) {
	nc := connectTestNATS(t)
	dropper := &recordingDropper{hits: make(chan struct{}, 8)}
	sub := NewForeignConnectSubscriber(dropper, daemonstate.NewPublisher(nc).Replica())
	require.NoError(t, sub.Start(nc))
	t.Cleanup(sub.Stop)
	require.NoError(t, nc.Flush())

	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, replica := range []string{"", "older-replica"} {
		payload, err := json.Marshal(daemonwire.Event{
			DaemonID: "d-1", UserID: "u-1", Type: daemonwire.EventConnected, At: at, Replica: replica,
		})
		require.NoError(t, err)
		require.NoError(t, nc.Publish(daemonwire.Subject("d-1", daemonwire.EventConnected), payload))
	}
	// A final ordered event is a barrier on this subscription's callback.
	daemonstate.NewPublisher(nc).ConnectedStream(context.Background(), "barrier", "u-1", "local", daemonwire.Build{}, at)
	require.NoError(t, nc.Flush())
	testkit.Receive(t, "the ordered connect", dropper.hits)
	require.Equal(t, []droppedStream{{"barrier", "u-1", at}}, dropper.calls())
}
