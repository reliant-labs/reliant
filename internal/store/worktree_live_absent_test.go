// Copyright (c) 2026 Reliant Labs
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

// A machine's answer that it does not have a live worktree's folder stands
// only while the row's activity_generation and the machine's connection are the
// ones it was saved with (worktreesweep absent.go). So saving it must not move
// the generation, which a changed last_active does by trigger, and the
// connection's attached_at must come back from the row's JSON equal to the
// lease's column. Either one off voids every answer as it is saved, and the
// sweep asks on every pass again with nothing failing.
func TestSavingAnAbsentAnswerLeavesItStanding(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	at := time.Now().Add(-time.Hour).UTC().Truncate(time.Microsecond)
	require.NoError(t, store.InsertWorktree(ctx, env.ORM, newWorktree("wt-absent", "absent", "feat/absent", at)))

	// Use a fixed connection time whose sub-millisecond component survives
	// database precision conversion, independently of lease freshness below.
	connected := time.Date(2026, time.December, 22, 12, 0, 0, 123456789, time.UTC)
	_, err := store.UpsertDaemonAttachment(ctx, env.ORM, &core.DaemonAttachment{DaemonID: "d-absent", UserID: "u-absent",
		Source: core.DaemonAttachmentSourceInbound, AttachedAt: connected, LastStreamActivity: time.Now().UTC()})
	require.NoError(t, err)
	session := func() time.Time {
		leases, err := store.ListFreshDaemonAttachmentsForUser(ctx, env.ORM, "u-absent", time.Now().Add(-time.Minute))
		require.NoError(t, err)
		require.Len(t, leases, 1)
		return leases[0].AttachedAt
	}
	require.NotZero(t, session().Nanosecond()%int(time.Millisecond), "the lease keeps microseconds, so the answer must too")

	before, err := store.GetWorktree(ctx, env.ORM, "wt-absent")
	require.NoError(t, err)
	answer := core.AbsentAnswer{At: time.Now().UTC(), Session: session(), Generation: before.ActivityGeneration, Owner: "d-owner"}
	require.NoError(t, store.MergeWorktreeCleanupMetadata(ctx, env.ORM, "wt-absent", func(m *core.CleanupMetadata, archived bool) bool {
		require.False(t, archived)
		m.LiveAbsent = map[string]core.AbsentAnswer{"d-absent": answer}
		return true
	}))

	after, err := store.GetWorktree(ctx, env.ORM, "wt-absent")
	require.NoError(t, err)
	require.Equal(t, before.ActivityGeneration, after.ActivityGeneration, "saving the answer moved the generation it is checked against")
	require.True(t, before.LastActive.Equal(after.LastActive), "saving the answer counted as use of the worktree: %s, then %s", before.LastActive, after.LastActive)

	require.NotNil(t, after.CleanupMetadata)
	require.Len(t, after.CleanupMetadata.LiveAbsent, 1)
	got := after.CleanupMetadata.LiveAbsent["d-absent"]
	require.True(t, got.Session.Equal(session()), "session read back as %s, the lease says %s", got.Session, session())
	require.True(t, got.At.Equal(answer.At), "at read back as %s, saved %s", got.At, answer.At)
	require.Equal(t, answer.Generation, got.Generation)
	require.Equal(t, answer.Owner, got.Owner)

	// The control: the generation the test compares does move on real use.
	require.NoError(t, store.NoteWorktreeUse(ctx, env.ORM, "wt-absent", time.Now().Add(-time.Minute)))
	used, err := store.GetWorktree(ctx, env.ORM, "wt-absent")
	require.NoError(t, err)
	require.Greater(t, used.ActivityGeneration, after.ActivityGeneration)
}
