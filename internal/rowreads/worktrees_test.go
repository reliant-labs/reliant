// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// The worktree rows keep the facade's guards: an empty id is refused before
// any query, a name or branch lookup with nothing to look up finds nothing,
// and a handle with no database fails every read and write.
func TestWorktreeRowsGuards(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := Of(repo)

	require.EqualError(t, r.CreateWorktree(ctx, nil), "worktree cannot be nil")
	require.EqualError(t, r.CreateWorktree(ctx, &core.Worktree{Name: "n"}), "worktree ID cannot be empty")
	require.EqualError(t, r.CreateWorktree(ctx, &core.Worktree{ID: "i"}), "worktree name cannot be empty")
	require.EqualError(t, r.UpdateWorktree(ctx, &core.Worktree{}), "worktree ID cannot be empty")
	require.EqualError(t, r.ArchiveWorktree(ctx, ""), "worktree ID cannot be empty")
	require.EqualError(t, r.UnarchiveWorktree(ctx, ""), "worktree ID cannot be empty")
	require.EqualError(t, r.UpdateWorktreeCleanupMetadata(ctx, "", nil), "worktree ID cannot be empty")
	require.EqualError(t, r.EnsureMainWorktree(ctx, ""), "project ID cannot be empty")
	_, err := r.AdoptWorktreeDaemon(ctx, "wt", "")
	require.EqualError(t, err, "worktree and daemon IDs cannot be empty")
	wt, err := r.GetLiveWorktreeByName(ctx, "", "main")
	require.NoError(t, err)
	assert.Nil(t, wt)
	rows, err := r.ListWorktreesByBranch(ctx, "p", "")
	require.NoError(t, err)
	assert.Nil(t, rows)

	require.ErrorIs(t, Reads{}.CreateWorktree(ctx, &core.Worktree{ID: "i", Name: "n"}), ErrNoDatabase)
	require.ErrorIs(t, Reads{}.ArchiveWorktree(ctx, "i"), ErrNoDatabase)
	_, err = Reads{}.ListWorktrees(ctx, core.WorktreeFilters{})
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = Reads{}.GetLiveChatIDForWorktree(ctx, "i")
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = Reads{}.SettleCheckoutTeardown(ctx, "i", db.CheckoutTeardownDone, "")
	require.ErrorIs(t, err, ErrNoDatabase)
}

// A workspace created through the rows is listed, found by name, archived
// (freeing its name) and unarchived, all through rowreads.Repo as the
// composition root hands it to the handlers.
func TestWorktreeRowsLifecycle(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	project, err := store.GetProject(ctx, repo.ORM(), "test-project")
	require.NoError(t, err)
	r := WithRepo(repo)

	at := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	require.NoError(t, r.CreateWorktree(ctx, &core.Worktree{
		ID: "wt-feat", Name: "feat", Path: "/ws/feat", Branch: "feat", BaseBranch: "main",
		ProjectID: project.ID, Status: 1, CreatedAt: at, UpdatedAt: at, LastActive: at,
	}))

	got, err := r.GetLiveWorktreeByName(ctx, project.ID, "feat")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "wt-feat", got.ID)
	byBranch, err := r.ListWorktreesByBranch(ctx, project.ID, "feat")
	require.NoError(t, err)
	require.Len(t, byBranch, 1)
	byID, err := r.ListWorktreesByIDs(ctx, []string{"wt-feat"})
	require.NoError(t, err)
	require.Len(t, byID, 1)

	require.NoError(t, r.ArchiveWorktree(ctx, "wt-feat"))
	got, err = r.GetLiveWorktreeByName(ctx, project.ID, "feat")
	require.NoError(t, err)
	assert.Nil(t, got, "an archived workspace holds no name")
	live, err := r.ListWorktrees(ctx, core.WorktreeFilters{ProjectID: &project.ID, Limit: 100})
	require.NoError(t, err)
	for _, w := range live {
		assert.NotEqual(t, "wt-feat", w.ID, "the active list holds no archived row")
	}

	require.NoError(t, r.UnarchiveWorktree(ctx, "wt-feat"))
	got, err = r.GetLiveWorktreeByName(ctx, project.ID, "feat")
	require.NoError(t, err)
	require.NotNil(t, got)

	chatID, err := r.GetLiveChatIDForWorktree(ctx, "wt-feat")
	require.NoError(t, err)
	assert.Empty(t, chatID)
	running, err := r.ListWorktreeIDsWithRunningChat(ctx, []string{"wt-feat"})
	require.NoError(t, err)
	assert.False(t, running["wt-feat"])
}
