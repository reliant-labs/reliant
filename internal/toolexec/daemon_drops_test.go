// Copyright (c) 2026 Reliant Labs
package toolexec

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/daemonoffline"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/pkg/daemonwire"
)

func TestStreamDrops_RemembersADropForTheGraceOnly(t *testing.T) {
	now := time.Date(2026, 12, 11, 5, 30, 35, 0, time.UTC)
	d := newStreamDrops()
	d.now = func() time.Time { return now }

	assert.True(t, d.droppedAt("d-1").IsZero(), "no drop heard")
	d.record("d-1", now.Add(-10*time.Second))
	assert.Equal(t, now.Add(-10*time.Second), d.droppedAt("d-1"))

	d.record("d-1", now.Add(-time.Minute))
	assert.Equal(t, now.Add(-10*time.Second), d.droppedAt("d-1"), "an older, late-arriving drop does not move it back")

	now = now.Add(DaemonReconnectGrace)
	assert.True(t, d.droppedAt("d-1").IsZero(), "a drop older than the grace can no longer move a deadline")

	var nilDrops *streamDrops
	assert.True(t, nilDrops.droppedAt("d-1").IsZero(), "a router without the watch reads no drop")
}

// A gateway whose clock runs ahead cannot stretch a wait past the grace from
// when the drop was heard.
func TestStreamDrops_ADropFromTheFutureCountsAsNow(t *testing.T) {
	now := time.Date(2026, 12, 11, 5, 30, 35, 0, time.UTC)
	d := newStreamDrops()
	d.now = func() time.Time { return now }
	d.record("d-1", now.Add(time.Hour))
	assert.Equal(t, now, d.droppedAt("d-1"))
}

func TestStreamDrops_IsBounded(t *testing.T) {
	now := time.Date(2026, 12, 11, 5, 30, 35, 0, time.UTC)
	d := newStreamDrops()
	d.now = func() time.Time { return now }
	for i := range maxTrackedDrops + 5 {
		d.record("d-"+strconv.Itoa(i), now)
	}
	assert.Len(t, d.at, maxTrackedDrops)
	assert.True(t, d.droppedAt("d-0").IsZero(), "the oldest is forgotten first")
	assert.False(t, d.droppedAt("d-"+strconv.Itoa(maxTrackedDrops+4)).IsZero())

	now = now.Add(DaemonReconnectGrace + time.Second)
	d.record("d-new", now)
	assert.Len(t, d.at, 1, "every drop past the grace is pruned")
}

// The router hears a gateway's disconnected event, and only that.
func TestStreamDropWatch_HearsTheGatewaysDisconnectedEvent(t *testing.T) {
	nc := startBridgeTestNATS(t)
	router := NewNATSDaemonRouter(nc, WithStreamDropWatch())
	t.Cleanup(func() { _ = router.Close() })

	publish := func(typ daemonwire.EventType, at time.Time) {
		data, err := json.Marshal(daemonwire.Event{DaemonID: reconnectDaemon, UserID: reconnectUser, Type: typ, At: at})
		require.NoError(t, err)
		require.NoError(t, nc.Publish(daemonwire.Subject(reconnectDaemon, typ), data))
	}
	connectedAt := time.Now().Add(-2 * time.Second)
	publish(daemonwire.EventConnected, connectedAt)
	dropped := time.Now().Add(-time.Second).UTC()
	publish(daemonwire.EventDisconnected, dropped)
	require.NoError(t, nc.Flush())

	testkit.Eventually(t, "the drop is heard", func() bool { return !router.drops.droppedAt(reconnectDaemon).IsZero() })
	assert.True(t, router.drops.droppedAt(reconnectDaemon).Equal(dropped))
}

// The prod failure of 2026-12-11: the daemon froze, was last heard more than
// the grace ago, and a gateway reaped its stream only now. The call made in
// the seconds before the daemon redials waits for it instead of failing at
// once with "no daemon connected".
func TestToolRequest_WaitsForADaemonAGatewayJustDropped(t *testing.T) {
	records := reconnectRecords(time.Now().Add(-2*DaemonReconnectGrace), nil)
	router, daemon := reconnectTestRouter(t, records)
	router.drops = newStreamDrops()
	router.drops.record(reconnectDaemon, time.Now().Add(-time.Second))
	daemon.connectAfter(300 * time.Millisecond)
	waits := &waitRecorder{}
	ctx := WithDaemonReconnectWait(context.Background(), waits.observe)

	resp, err := router.SendToolRequestSync(ctx, reconnectUser, shellRequest(tools.ShellToolName, `{"command":"ls"}`))
	require.NoError(t, err, "a daemon whose stream was dropped a second ago is waited for")
	assert.True(t, resp.Success)
	assert.Len(t, daemon.toolRequests(), 1)
	started, ended := waits.snapshot()
	assert.Equal(t, []string{reconnectDaemon}, started)
	assert.Equal(t, []bool{true}, ended)
}

// A drop heard long ago, or about another daemon, changes nothing: a daemon
// away longer than the grace still fails at once.
func TestToolRequest_AnOldOrUnrelatedDropDoesNotWait(t *testing.T) {
	for name, drop := range map[string]struct {
		daemonID string
		at       time.Duration
	}{
		"dropped long ago":      {reconnectDaemon, -2 * DaemonReconnectGrace},
		"another daemon's drop": {"d-other", -time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			router, _ := reconnectTestRouter(t, reconnectRecords(time.Now().Add(-time.Hour), nil))
			router.drops = newStreamDrops()
			router.drops.record(drop.daemonID, time.Now().Add(drop.at))
			ctx := WithDaemonReconnectWait(context.Background(), nil)

			start := time.Now()
			_, err := router.SendToolRequestSync(ctx, reconnectUser, shellRequest(tools.ShellToolName, `{"command":"ls"}`))
			require.Error(t, err)
			assert.True(t, daemonoffline.IsError(err))
			assert.NotContains(t, err.Error(), "waited")
			assert.Less(t, time.Since(start), 30*time.Second)
		})
	}
}
