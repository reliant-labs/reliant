package store_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

func TestProjectPathDismissalsAreScopedToUserOrgAndPath(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	const path = "/shared/project"

	// Every tenant uses the same filesystem path. Purge real projects so the
	// assertions cover both recording the scope and reading/clearing it.
	type scope struct {
		user string
		org  string
	}
	scopes := []scope{
		{"alice", ""}, {"alice", "org-a"}, {"alice", "org-b"},
		{"bob", ""}, {"bob", "org-a"}, {"bob", "org-b"},
	}
	project := func(id string, s scope, p string) *core.Project {
		var orgID *string
		if s.org != "" {
			orgID = &s.org
		}
		return &core.Project{ID: id, UserID: s.user, OrgID: orgID, Name: "project", Path: p,
			CreatedAt: now, UpdatedAt: now, LastActive: now}
	}
	for i, s := range scopes {
		for j, p := range []string{path, path + "-other"} {
			id := fmt.Sprintf("deleted-%d-%d", i, j)
			row := project(id, s, p)
			require.NoError(t, store.InsertProject(ctx, env.Repo.ORM(), row))
			_, err := store.ScheduleProjectDeletion(ctx, env.ORM, id, s.user, now, row.Decision())
			require.NoError(t, err)
			require.NoError(t, store.DeleteUserProject(ctx, env.ORM, id, s.user))
		}
	}
	check := func(s scope, p string, want bool) {
		t.Helper()
		got, err := store.ProjectPathDismissed(ctx, env.ORM, s.user, []string{s.org}, p)
		require.NoError(t, err)
		require.Equal(t, want, got, "user=%s org=%q path=%s", s.user, s.org, p)
	}
	for _, s := range scopes {
		check(s, path, true)
		check(s, path+"-unknown", false)
	}
	check(scope{"outsider", "org-a"}, path, false)
	check(scope{"alice", "org-c"}, path, false)
	got, err := store.ProjectPathDismissed(ctx, env.ORM, "alice", []string{"org-c", "org-b"}, path)
	require.NoError(t, err)
	require.True(t, got, "any authorized org may supply the dismissal")

	// Explicit creation clears exactly its own (user, org, path) tuple.
	// Check every remaining tenant after each clear, including the no-org case.
	for i, s := range scopes {
		require.NoError(t, store.InsertProject(ctx, env.Repo.ORM(), project(fmt.Sprintf("recreated-%d", i), s, path)))
		for j, other := range scopes {
			check(other, path, j > i)
			check(other, path+"-other", true)
		}
	}
}
