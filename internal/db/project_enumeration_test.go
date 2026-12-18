package db

import (
	"github.com/reliant-labs/reliant/internal/store"

	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestListProjects_AllSnapshot(t *testing.T) {
	t.Parallel()
	repo, cleanup := SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := t.Context()
	owner := uuid.NewString()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, id := range []string{"c", "a", "b"} {
		require.NoError(t, store.InsertProject(ctx, repo.ORM(), &Project{ID: owner + id, UserID: owner, Name: id, Path: "/" + id, CreatedAt: now, UpdatedAt: now, LastActive: now}))
	}
	// Equal activity timestamps have a unique, deterministic order.
	first, err := store.ListProjects(ctx, repo.ORM(), ProjectFilters{UserID: owner, Limit: 1})
	require.NoError(t, err)
	require.Len(t, first, 1)
	require.Equal(t, owner+"a", first[0].ID)
	snapshot, err := store.ListProjects(ctx, repo.ORM(), ProjectFilters{UserID: owner, All: true, Limit: 1, Offset: 1})
	require.NoError(t, err)
	require.Len(t, snapshot, 3)
	for i, id := range []string{"a", "b", "c"} {
		require.Equal(t, owner+id, snapshot[i].ID)
	}
	// An unread project now jumps ahead of the first page. A complete read
	// retains it, whereas continuing at offset 1 would miss it.
	require.NoError(t, store.TouchProject(ctx, repo.ORM(), owner+"c", owner))
	after, err := store.ListProjects(ctx, repo.ORM(), ProjectFilters{UserID: owner, All: true})
	require.NoError(t, err)
	require.Len(t, after, 3)
	require.Equal(t, owner+"c", after[0].ID)
	require.Equal(t, owner+"c", snapshot[2].ID)
}
