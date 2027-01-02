// Copyright (c) 2025 Reliant Labs

package app

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/dblock"
)

type fakePruner struct {
	mu      sync.Mutex
	cutoffs []time.Time
	erased  int
	err     error
	called  chan struct{}
}

func (f *fakePruner) EraseDeletedUsersConnectionEvents(context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.erased++
	return 1, f.err
}

func (f *fakePruner) PruneConnectionEvents(_ context.Context, before time.Time) (int64, error) {
	f.mu.Lock()
	f.cutoffs = append(f.cutoffs, before)
	f.mu.Unlock()
	f.called <- struct{}{}
	return 3, f.err
}

func TestConnectionEventRetention_PrunesPastTheRetentionDaily(t *testing.T) {
	now := time.Date(2027, 3, 1, 3, 0, 0, 0, time.UTC)
	pruner := &fakePruner{called: make(chan struct{}, 4)}
	asked := make(chan time.Duration, 4)
	fire := make(chan time.Time)
	r := &ConnectionEventRetention{vault: pruner, now: func() time.Time { return now },
		after: func(d time.Duration) <-chan time.Time { asked <- d; return fire }}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	wait := func() {
		t.Helper()
		select {
		case <-pruner.called:
		case <-time.After(5 * time.Second):
			t.Fatal("no prune ran")
		}
	}
	wait()
	require.Equal(t, 24*time.Hour, <-asked, "the next pass is a day away")
	fire <- time.Time{}
	wait()

	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop")
	}
	pruner.mu.Lock()
	defer pruner.mu.Unlock()
	require.Len(t, pruner.cutoffs, 2)
	require.Equal(t, 2, pruner.erased, "every pass also takes deleted accounts out")
	require.Equal(t, now.Add(-400*24*time.Hour), pruner.cutoffs[0], "rows older than 400 days go")
	require.Equal(t, 400*24*time.Hour, connections.EventRetention)
}

func TestConnectionEventRetention_AFailedPassIsRetriedByTheNext(t *testing.T) {
	pruner := &fakePruner{called: make(chan struct{}, 4), err: errors.New("db down")}
	fire := make(chan time.Time)
	r := &ConnectionEventRetention{vault: pruner, now: time.Now, after: func(time.Duration) <-chan time.Time { return fire }}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	<-pruner.called
	fire <- time.Time{}
	select {
	case <-pruner.called:
	case <-time.After(5 * time.Second):
		t.Fatal("the loop stopped after a failure")
	}
	cancel()
	require.NoError(t, <-done)
}

type heldLocker struct {
	dblock.Service
	held bool
	took int
}

func (l *heldLocker) TryLock(context.Context, dblock.Key) (func(), bool, error) {
	if l.held {
		return func() {}, false, nil
	}
	l.took++
	return func() { l.took-- }, true, nil
}

func TestConnectionEventRetention_OnlyTheReplicaHoldingTheLockPrunes(t *testing.T) {
	pruner := &fakePruner{called: make(chan struct{}, 4)}
	lock := &heldLocker{held: true}
	r := &ConnectionEventRetention{vault: pruner, locker: lock, now: time.Now}
	r.pass(context.Background())
	require.Empty(t, pruner.called, "another replica holds the lock: nothing is pruned")
	require.Zero(t, pruner.erased, "nor erased")

	lock.held = false
	r.pass(context.Background())
	require.Len(t, pruner.called, 1)
	require.Zero(t, lock.took, "the lock is released when the pass ends")
}
