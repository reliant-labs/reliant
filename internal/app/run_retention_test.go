// Copyright (c) 2026 Reliant Labs
package app

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// startRunRetention runs a RunRetention whose ticker and pass the test
// controls: each pass is reported on the returned channel instead of
// touching a database, and a send on tick is the hour going by.
func startRunRetention(t *testing.T, eventLog time.Duration) (passes chan struct{}, tick chan time.Time) {
	t.Helper()
	r, err := NewRunRetention(RunRetentionDeps{RunEventLogRetention: eventLog})
	require.NoError(t, err)
	passes, tick = make(chan struct{}, 8), make(chan time.Time)
	r.tick = func() (<-chan time.Time, func()) { return tick, func() {} }
	r.runPass = func(context.Context, time.Time) { passes <- struct{}{} }
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	go func() { stopped <- r.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-stopped:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Error("Run did not return after its context ended")
		}
	})
	return passes, tick
}

func waitRunRetentionPass(t *testing.T, passes chan struct{}) {
	t.Helper()
	select {
	case <-passes:
	case <-time.After(5 * time.Second):
		t.Fatal("no run retention pass ran")
	}
}

// The first pass runs at start, with no delay, and then one per tick.
func TestRunRetention_PassesAtStartThenEachTick(t *testing.T) {
	passes, tick := startRunRetention(t, 90*24*time.Hour)
	waitRunRetentionPass(t, passes)
	tick <- time.Time{}
	waitRunRetentionPass(t, passes)
}

// With the event log's retention at 0 the loop still runs: the run-start
// keys are pruned regardless (the pass skips the log).
func TestRunRetention_RunsWithTheLogRetentionOff(t *testing.T) {
	passes, _ := startRunRetention(t, 0)
	waitRunRetentionPass(t, passes)
}
