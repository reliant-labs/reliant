package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// An activation's carry over Postgres: the first save inserts revision 1, a
// save compares and sets on the revision read, a stale one is a conflict,
// a reset empties it at the next revision, each run's record is written
// once, and the carry goes with its trigger.
func TestWorkflowCarry(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := env.SQL.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	exec(`INSERT INTO triggers (id, user_id, project_id, name, kind, workflow) VALUES ('t1', $1, $2, 'weekly', 'schedule', 'wf')`, storetest.SeedUserID, storetest.SeedProjectID)
	exec(`INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active) VALUES ('c1','c1',$1,$2,now(),now(),now())`, storetest.SeedProjectID, storetest.SeedUserID)
	exec(`INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at) VALUES ('run-1','c1','wf','run-1',now())`)

	none, err := store.GetActivationCarry(ctx, env.ORM, "t1")
	require.NoError(t, err)
	assert.Zero(t, none.Revision)
	assert.Empty(t, none.Value)

	at := time.Date(2026, 12, 14, 13, 0, 0, 0, time.UTC)
	rev, err := store.SaveActivationCarry(ctx, env.ORM, store.ActivationCarry{TriggerID: "t1", Value: map[string]any{"n": 1}, RunID: "run-1", RunStatus: "completed", FinishedAt: &at}, 0)
	require.NoError(t, err)
	assert.Equal(t, int64(1), rev)
	_, err = store.SaveActivationCarry(ctx, env.ORM, store.ActivationCarry{TriggerID: "t1", Value: map[string]any{"n": 9}}, 0)
	require.ErrorIs(t, err, store.ErrCarryConflict, "a second first save loses")
	rev, err = store.SaveActivationCarry(ctx, env.ORM, store.ActivationCarry{TriggerID: "t1", Value: map[string]any{"n": 2}, CarryVersion: "v2", RunID: "run-2", RunStatus: "failed"}, 1)
	require.NoError(t, err)
	assert.Equal(t, int64(2), rev)
	_, err = store.SaveActivationCarry(ctx, env.ORM, store.ActivationCarry{TriggerID: "t1", Value: map[string]any{"n": 3}}, 1)
	require.ErrorIs(t, err, store.ErrCarryConflict, "a stale revision loses")

	got, err := store.GetActivationCarry(ctx, env.ORM, "t1")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"n": float64(2)}, got.Value)
	assert.Equal(t, "v2", got.CarryVersion)
	assert.Equal(t, "failed", got.RunStatus)
	assert.Nil(t, got.FinishedAt)

	_, err = store.ResetActivationCarry(ctx, env.ORM, "t1", 1, "u-person")
	require.ErrorIs(t, err, store.ErrCarryConflict)
	reset, err := store.ResetActivationCarry(ctx, env.ORM, "t1", 2, "u-person")
	require.NoError(t, err)
	assert.Equal(t, int64(3), reset.Revision)
	assert.Empty(t, reset.Value)
	assert.Empty(t, reset.RunID)
	assert.Equal(t, "u-person", reset.ResetBy)
	require.NotNil(t, reset.ResetAt)
	var resets int
	require.NoError(t, env.SQL.QueryRowContext(ctx, `SELECT count(*) FROM trigger_changes WHERE trigger_id = 't1' AND operation = 'reset_carry'`).Scan(&resets))
	assert.Equal(t, 1, resets, "the reset is in the trigger's configuration history")

	require.NoError(t, store.RecordCarryRun(ctx, env.ORM, store.CarryRun{RunID: "run-1", TriggerID: "t1", CarryOut: map[string]any{"n": 1}, RevisionOut: 1, Outcome: "saved"}))
	require.NoError(t, store.RecordCarryRun(ctx, env.ORM, store.CarryRun{RunID: "run-1", TriggerID: "t1", Outcome: "conflict"}), "a retried record changes nothing")
	require.NoError(t, store.RecordCarryRun(ctx, env.ORM, store.CarryRun{RunID: "no-such-run", TriggerID: "t1", Outcome: "saved"}), "a run with no row records nothing")
	r, found, err := store.GetCarryRun(ctx, env.ORM, "run-1")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "saved", r.Outcome)
	assert.Nil(t, r.CarryIn)
	assert.Equal(t, map[string]any{"n": float64(1)}, r.CarryOut)
	_, found, err = store.GetCarryRun(ctx, env.ORM, "no-such-run")
	require.NoError(t, err)
	assert.False(t, found)

	exec(`DELETE FROM triggers WHERE id = 't1'`)
	gone, err := store.GetActivationCarry(ctx, env.ORM, "t1")
	require.NoError(t, err)
	assert.Zero(t, gone.Revision, "the carry goes with its trigger")
}
