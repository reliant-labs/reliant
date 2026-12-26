// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/stallwatch"
	"github.com/reliant-labs/reliant/internal/toolexec/bootstrap"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonstate"
)

// stalledWatcher is a Watcher that has just recorded a stall.
func stalledWatcher(t *testing.T, d *daemonClient, length time.Duration) *stallwatch.Watcher {
	t.Helper()
	end := time.Now()
	var mu sync.Mutex
	readings := []time.Time{end.Add(-length), end}
	w := stallwatch.New(stallwatch.Config{
		Read: func() stallwatch.Pressure {
			return stallwatch.Pressure{OK: true, MemoryFull: 86, MemorySome: 88, Machine: stallwatch.Memory{Total: 126 << 30, Available: 4 << 30}}
		},
		OnStall:  d.recordStall,
		Interval: time.Millisecond,
		// The first reading starts the clock, the second is one tick late
		// by length; every later one is on time.
		Now: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			now := readings[0]
			if len(readings) > 1 {
				readings = readings[1:]
			} else {
				readings[0] = now.Add(time.Millisecond)
			}
			return now
		},
	})
	return w
}

// On 2026-12-15 the daemon's record said only "disconnected": the freeze that
// caused it was in sar, on the machine. A disconnect right after a stall now
// names it, and the stall is recorded and logged on its own.
func TestADisconnectAfterAStallNamesIt(t *testing.T) {
	dataDir := t.TempDir()
	require.NoError(t, daemonstate.Init(dataDir, daemonstate.Startup{}))
	d := &daemonClient{bootCfg: bootstrap.DaemonBootstrapConfig{DataDir: dataDir}}
	d.stallWatch = stalledWatcher(t, d, 230*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go d.stallWatch.Run(ctx)
	require.Eventually(t, func() bool {
		state, err := daemonstate.Read(dataDir)
		return err == nil && state.LastStall != nil
	}, 5*time.Second, time.Millisecond, "the stall is recorded")

	d.recordStream(daemonstate.StreamDisconnected, "daemon stream receive: unavailable: daemon-gateway has read nothing from this stream for over 1m30s")

	state, err := daemonstate.Read(dataDir)
	require.NoError(t, err)
	assert.Contains(t, state.StreamDetail, "has read nothing from this stream")
	assert.Contains(t, state.StreamDetail, "the daemon was frozen for 3m50s by a machine out of memory")
	require.NotNil(t, state.LastStall)
	assert.Equal(t, 1, state.Stalls)
	assert.Equal(t, "memory", state.LastStall.Cause)
	assert.Equal(t, int64(230_000), state.LastStall.DurationMS)
}
