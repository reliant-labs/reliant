// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

func TestPruneConnectionEventsDeletesOldestFirstInBatchesAndKeepsTheRest(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	conn := pinnedConnection(t, env, "alice", "pinned")
	// More rows than one batch (5000), all past the cutoff, plus recent ones.
	_, err := env.SQL.Exec(`INSERT INTO connection_events (connection_id, user_id, kind, actor, at)
		SELECT $1, 'alice', 'used', 'worker', now() - interval '500 days' + (g * interval '1 second') FROM generate_series(1, 5200) g`, conn.ID)
	require.NoError(t, err)
	_, err = env.SQL.Exec(`INSERT INTO connection_events (connection_id, user_id, kind, actor, at)
		SELECT $1, 'alice', 'used', 'worker', now() - interval '1 day' FROM generate_series(1, 30)`, conn.ID)
	require.NoError(t, err)

	n, err := store.PruneConnectionEvents(ctx, env.ORM, time.Now().Add(-400*24*time.Hour))
	require.NoError(t, err)
	assert.EqualValues(t, 5200, n, "every old row, over two batches")
	var left int
	require.NoError(t, env.SQL.QueryRow(`SELECT count(*) FROM connection_events WHERE connection_id = $1`, conn.ID).Scan(&left))
	assert.Equal(t, 31, left, "the recent rows and the creation row remain")
}

func TestUpdateConnectionEventOutcomeMarksOnlyAnUnsentSentRow(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	conn := pinnedConnection(t, env, "alice", "pinned")
	mk := func(kind string) int64 {
		id, err := store.InsertConnectionEvent(ctx, env.ORM, core.ConnectionEvent{ConnectionID: conn.ID, UserID: "alice", Kind: kind, Actor: "worker", Outcome: "x"})
		require.NoError(t, err)
		return id
	}
	unsent, answered, used := mk(core.ConnectionEventSent), mk(core.ConnectionEventSent), mk(core.ConnectionEventUsed)
	require.NoError(t, store.UpdateConnectionEventStatus(ctx, env.ORM, answered, 200))
	for _, id := range []int64{unsent, answered, used} {
		require.NoError(t, store.UpdateConnectionEventOutcome(ctx, env.ORM, id, core.ConnectionOutcomeError))
	}
	outcome := func(id int64) string {
		var o string
		require.NoError(t, env.SQL.QueryRow(`SELECT outcome FROM connection_events WHERE id = $1`, id).Scan(&o))
		return o
	}
	assert.Equal(t, core.ConnectionOutcomeError, outcome(unsent))
	assert.Equal(t, "x", outcome(answered), "a request that was answered was made")
	assert.Equal(t, "x", outcome(used))
}

func TestQueryConnectionEventsAcceptsAFiveHundredAndOneRowLimit(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	conn := pinnedConnection(t, env, "alice", "pinned")
	_, err := env.SQL.Exec(`INSERT INTO connection_events (connection_id, user_id, kind, actor) SELECT $1, 'alice', 'used', 'worker' FROM generate_series(1, 600)`, conn.ID)
	require.NoError(t, err)
	for limit, want := range map[int]int{0: 100, 7: 7, 500: 500, 501: 501, 502: 100, 5000: 100} {
		evs, err := store.QueryConnectionEvents(ctx, env.ORM, core.ConnectionEventFilter{ConnectionID: conn.ID, Limit: limit})
		require.NoError(t, err)
		assert.Len(t, evs, want, "limit %d", limit)
	}
}
