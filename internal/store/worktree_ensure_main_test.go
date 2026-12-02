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

// EnsureMainWorktree gives a project the main worktree ListWorktrees used to
// create as it read: named after its default branch, on its path, once.
func TestEnsureMainWorktree(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	insert := func(id string, branch *string) {
		t.Helper()
		require.NoError(t, store.InsertProject(ctx, env.ORM, &core.Project{
			ID: id, UserID: "user-a", Name: id, Path: "/srv/" + id, DefaultBranch: branch,
			CreatedAt: now, UpdatedAt: now, LastActive: now,
		}))
	}
	mains := func(id string) []*core.Worktree {
		t.Helper()
		rows, err := store.ListWorktrees(ctx, env.ORM, core.WorktreeFilters{ProjectID: &id, MainOnly: true})
		require.NoError(t, err)
		return rows
	}

	insert("proj-plain", nil)
	created, err := store.EnsureMainWorktree(ctx, env.ORM, "proj-plain", now)
	require.NoError(t, err)
	assert.True(t, created)
	got := mains("proj-plain")
	require.Len(t, got, 1)
	assert.Equal(t, "main", got[0].Name, "no default branch: main")
	assert.Equal(t, "main", got[0].Branch)
	assert.Equal(t, "/srv/proj-plain", got[0].Path)
	assert.True(t, got[0].IsMain)

	created, err = store.EnsureMainWorktree(ctx, env.ORM, "proj-plain", now)
	require.NoError(t, err)
	assert.False(t, created, "a second call is a no-op")
	assert.Len(t, mains("proj-plain"), 1)

	trunk := "trunk"
	insert("proj-trunk", &trunk)
	_, err = store.EnsureMainWorktree(ctx, env.ORM, "proj-trunk", now)
	require.NoError(t, err)
	got = mains("proj-trunk")
	require.Len(t, got, 1)
	assert.Equal(t, "trunk", got[0].Name, "named after the default branch")

	created, err = store.EnsureMainWorktree(ctx, env.ORM, "proj-missing", now)
	require.NoError(t, err)
	assert.False(t, created, "no project, nothing stored")
}

// A project created for a forge app gets its main worktree with it.
func TestEnsureProjectForAppCreatesTheMainWorktree(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()

	res, err := store.EnsureProjectForApp(ctx, env.ORM, store.EnsureProjectForAppInput{
		OrgID: "org-a", UserID: "user-a", Remote: "github.com/acme/shop", AppName: "shop",
	})
	require.NoError(t, err)
	require.True(t, res.Created)
	rows, err := store.ListWorktrees(ctx, env.ORM, core.WorktreeFilters{ProjectID: &res.ProjectID, MainOnly: true})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.True(t, rows[0].IsMain)
}
