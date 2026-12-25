// Copyright (c) 2025 Reliant Labs
package rowreads_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// Archiving a marked worktree by hand, and restoring it, tell its owner's Inbox
// once each; one without a mark was never an item there.
func TestArchivingAMarkedWorktreeTellsTheInbox(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	r := rowreads.WithRepo(repo)
	old := time.Now().UTC().Add(-48 * time.Hour)
	for _, id := range []string{"marked", "plain"} {
		require.NoError(t, r.CreateWorktree(ctx, &db.Worktree{
			ID: id, Name: id, Path: t.TempDir(), Branch: id, BaseBranch: "main", ProjectID: "test-project",
			Status: 2, CreatedAt: old, UpdatedAt: old, LastActive: old,
		}))
	}
	ok, err := store.MarkWorktreeForReclaim(ctx, repo.ORM(), "marked", "m-1", time.Now(), nil, core.ArchivedBecauseLanded)
	require.NoError(t, err)
	require.True(t, ok)

	events := func() int {
		updates, err := store.UserUpdatesSince(ctx, repo.ORM(), "test-user", 0, 1000)
		require.NoError(t, err)
		n := 0
		for _, u := range updates {
			if u.EntityID == string(core.RefetchInbox) {
				n++
			}
		}
		return n
	}
	require.NoError(t, r.ArchiveWorktree(ctx, "plain"))
	require.NoError(t, r.UnarchiveWorktree(ctx, "plain"))
	require.Zero(t, events())
	require.NoError(t, r.ArchiveWorktree(ctx, "marked"))
	require.Equal(t, 1, events())
	require.NoError(t, r.UnarchiveWorktree(ctx, "marked"))
	require.Equal(t, 2, events())
}
