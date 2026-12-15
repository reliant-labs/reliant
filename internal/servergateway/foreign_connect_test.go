// Copyright (c) 2026 Reliant Labs

package servergateway

import (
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

	here.Connected("d-own", "u-1", "local", daemonwire.Build{})
	elsewhere.Activity("d-moved", "u-1", "local", "tool call shell")
	elsewhere.Disconnected("d-moved", "u-1", "local")
	before := time.Now()
	elsewhere.Connected("d-moved", "u-1", "local", daemonwire.Build{})
	require.NoError(t, nc.Flush())

	// One subscription handles its messages in publish order, so the own
	// connect published first was handled (and ignored) before this one.
	testkit.Receive(t, "the other replica's connect", dropper.hits)
	calls := dropper.calls()
	require.Len(t, calls, 1)
	require.Equal(t, "d-moved", calls[0].daemonID)
	require.Equal(t, "u-1", calls[0].userID)
	require.False(t, calls[0].at.Before(before.Add(-time.Second)), "the event's time is when the other replica connected")
}

// A connect from a gateway that predates Replica carries none, and is another
// replica's by construction: this one stamps every event it publishes.
func TestForeignConnectSubscriberTreatsAnUnstampedConnectAsForeign(t *testing.T) {
	nc := connectTestNATS(t)
	dropper := &recordingDropper{hits: make(chan struct{}, 8)}
	sub := NewForeignConnectSubscriber(dropper, daemonstate.NewPublisher(nc).Replica())
	require.NoError(t, sub.Start(nc))
	t.Cleanup(sub.Stop)
	require.NoError(t, nc.Flush())

	payload, err := json.Marshal(daemonwire.Event{
		DaemonID: "d-1", UserID: "u-1", Type: daemonwire.EventConnected, At: time.Now().UTC(),
	})
	require.NoError(t, err)
	require.NoError(t, nc.Publish(daemonwire.Subject("d-1", daemonwire.EventConnected), payload))
	require.NoError(t, nc.Flush())

	testkit.Receive(t, "the unstamped connect", dropper.hits)
	require.Equal(t, "d-1", dropper.calls()[0].daemonID)
}
