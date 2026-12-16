// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// The trigger_events rows the facade gave up: a firing recorded through Repo
// is found by its dedupe key, a second firing of that key is not written, and
// a miss is core.ErrTriggerEventNotFound.
func TestTriggerEventRows(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := WithRepo(repo)

	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	ev := &core.TriggerEvent{ID: uuid.NewString(), UserID: "u1", Kind: core.TriggerEventKindSchedule,
		DedupeKey: "rowreads-fire", OccurredAt: now, CreatedAt: now, Payload: map[string]any{}, Outcome: core.TriggerEventPending}
	created, err := r.CreateTriggerEvent(ctx, ev)
	require.NoError(t, err)
	require.True(t, created)
	dup := *ev
	dup.ID = uuid.NewString()
	created, err = r.CreateTriggerEvent(ctx, &dup)
	require.NoError(t, err)
	require.False(t, created, "a second firing of one dedupe key is not written")

	got, err := r.GetTriggerEventByDedupe(ctx, core.TriggerEventKindSchedule, "rowreads-fire")
	require.NoError(t, err)
	require.Equal(t, ev.ID, got.ID)
	_, err = r.GetTriggerEventByDedupe(ctx, core.TriggerEventKindSchedule, "never-fired")
	require.ErrorIs(t, err, core.ErrTriggerEventNotFound)

	prior, err := r.PriorTriggerFailures(ctx, "u1", []string{"trg"}, []time.Time{now}, time.Hour)
	require.NoError(t, err)
	require.Equal(t, []*time.Time{nil}, prior)
}

// The guards hold: no event, an empty dedupe key and no user are refused
// before any query, and a handle with no database fails every call.
func TestTriggerEventRowsGuards(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := Of(repo)

	_, err := r.CreateTriggerEvent(ctx, nil)
	require.EqualError(t, err, "trigger event cannot be nil")
	_, err = r.CreateTriggerEvent(ctx, &core.TriggerEvent{ID: "e", Kind: core.TriggerEventKindSchedule})
	require.EqualError(t, err, "trigger event dedupe key cannot be empty")
	_, err = r.GetTriggerEventByDedupe(ctx, core.TriggerEventKindSchedule, "")
	require.EqualError(t, err, "trigger event dedupe key cannot be empty")
	_, err = r.PriorTriggerFailures(ctx, "", nil, nil, time.Hour)
	require.EqualError(t, err, "user ID cannot be empty")

	_, err = Reads{}.CreateTriggerEvent(ctx, &core.TriggerEvent{DedupeKey: "k"})
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = Reads{}.GetTriggerEventByDedupe(ctx, core.TriggerEventKindSchedule, "k")
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = Reads{}.PriorTriggerFailures(ctx, "u1", nil, nil, time.Hour)
	require.ErrorIs(t, err, ErrNoDatabase)
}
