// Copyright (c) 2025 Reliant Labs
package worktreesweep

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/dblock"
)

// SweepAsLeader takes dblock.WorktreeSweep, the key every replica (and the
// releases before the sweep took a dblock.Service) elects on, and sweeps only
// while it holds it.
func TestSweepAsLeader_SweepsOnlyWhileHoldingTheWorktreeSweepLock(t *testing.T) {
	t.Parallel()

	for _, held := range []bool{false, true} {
		store := newFakeStore("d")
		store.add("a", true, nil)
		sender := &scriptSender{answer: locked}
		var asked []dblock.Key
		released := false
		leader := &dblock.MockService{TryLockFunc: func(_ context.Context, key dblock.Key) (func(), bool, error) {
			asked = append(asked, key)
			return func() { released = true }, held, nil
		}}

		require.NoError(t, New(store, sender).WithLeaderLock(leader).SweepAsLeader(context.Background()))

		assert.Equal(t, []dblock.Key{dblock.WorktreeSweep}, asked)
		assert.Equal(t, held, len(sender.requests) > 0, "held=%v: a replica sweeps exactly when it holds the lock", held)
		assert.Equal(t, held, released, "held=%v: a held lock is released after the pass", held)
	}
}

// A sweeper built without a leader lock refuses to sweep as leader rather
// than racing every other replica's pass.
func TestSweepAsLeader_RefusesWithoutALeaderLock(t *testing.T) {
	t.Parallel()

	store := newFakeStore("d")
	store.add("a", true, nil)
	sender := &scriptSender{answer: locked}

	require.Error(t, New(store, sender).SweepAsLeader(context.Background()))
	assert.Empty(t, sender.requests)
}
