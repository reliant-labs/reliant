package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// The latest dispatched turn stands, whatever order the writes arrive in, and
// the record goes with its thread.
func TestThreadRequestSnapshot(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	require.NoError(t, store.InsertChat(ctx, env.ORM, convChat("snap-chat", at)))
	_, err := store.InsertThread(ctx, env.ORM, &core.Thread{ID: "snap-thread", ChatID: "snap-chat"})
	require.NoError(t, err)
	put := func(snapshot string, turnAt time.Time) {
		t.Helper()
		require.NoError(t, store.PutThreadRequestSnapshot(ctx, env.ORM, "snap-thread", snapshot, turnAt))
	}
	requireStored := func(want string) {
		t.Helper()
		got, found, err := store.GetThreadRequestSnapshot(ctx, env.ORM, "snap-thread")
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, want, got)
	}

	_, found, err := store.GetThreadRequestSnapshot(ctx, env.ORM, "snap-thread")
	require.NoError(t, err)
	require.False(t, found)

	put("a", at)
	put("b", at.Add(time.Minute))
	put("a", at)
	requireStored("b")
	// Unchanged, but its time moves: a retry between the two is still late.
	put("b", at.Add(3*time.Minute))
	put("c", at.Add(2*time.Minute))
	requireStored("b")
	// A retry of the same turn has its dispatch time.
	put(`{"prompt":"\u0000"}`, at.Add(3*time.Minute))
	requireStored(`{"prompt":"\u0000"}`)

	require.Error(t, store.PutThreadRequestSnapshot(ctx, env.ORM, "no-such-thread", "a", at))
	_, err = env.SQL.Exec(`DELETE FROM threads WHERE id = 'snap-thread'`)
	require.NoError(t, err)
	_, found, err = store.GetThreadRequestSnapshot(ctx, env.ORM, "snap-thread")
	require.NoError(t, err)
	require.False(t, found)
}
