package store_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// An Engine app's hidden app project is created once per service account,
// however many first starts race for it, and is never listed: not in the
// app's own list, nor among an org's shared projects or tagged candidates.
func TestEnsureEngineAppProject(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	const app, org = "svc-app-1", "org-acme"

	var (
		wg  sync.WaitGroup
		ids [8]string
	)
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, err := store.EnsureEngineAppProject(ctx, env.ORM, app, org)
			if err == nil {
				ids[i] = p.ID
			}
		}()
	}
	wg.Wait()
	for _, id := range ids {
		require.NotEmpty(t, id)
		require.Equal(t, ids[0], id, "concurrent first starts share one app project")
	}

	p, err := store.EnsureEngineAppProject(ctx, env.ORM, app, org)
	require.NoError(t, err)
	require.Equal(t, ids[0], p.ID)
	require.Equal(t, app, p.UserID)
	require.Equal(t, org, *p.OrgID)
	require.NotNil(t, p.Kind)
	require.Equal(t, core.ProjectKindEngineApp, *p.Kind)
	require.False(t, p.IsGitRepo)
	require.Nil(t, p.RemoteURL)
	require.Equal(t, store.EngineAppProjectPathPrefix+app, p.Path)

	// Another app gets its own.
	other, err := store.EnsureEngineAppProject(ctx, env.ORM, "svc-app-2", org)
	require.NoError(t, err)
	require.NotEqual(t, p.ID, other.ID)

	// The app's org is fixed: the same service account in another org is
	// refused, never handed the first org's project.
	_, err = store.EnsureEngineAppProject(ctx, env.ORM, app, "org-other")
	require.Error(t, err)

	// Never listed, even next to an ordinary project of the same owner, and
	// even if it were shared with the org and tagged.
	now := time.Now().UTC()
	require.NoError(t, store.InsertProject(ctx, env.ORM, &core.Project{
		ID: "app-repo", UserID: app, OrgID: ptrTo(org), Name: "repo", Path: "/p/repo", CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	_, err = env.SQL.ExecContext(ctx, `UPDATE projects SET visibility = 'org', tags = '{support}' WHERE id = $1`, p.ID)
	require.NoError(t, err)

	own, err := store.ListProjects(ctx, env.ORM, core.ProjectFilters{UserID: app})
	require.NoError(t, err)
	require.Equal(t, []string{"app-repo"}, projectIDs(own))

	shared, err := store.ListSharedProjects(ctx, env.ORM, core.SharedProjectFilters{OrgID: org, ViewerUserID: "a-person"})
	require.NoError(t, err)
	require.NotContains(t, projectIDs(shared), p.ID)

	tagged, err := store.ListTaggedProjectCandidates(ctx, env.ORM, store.ProjectCandidates{OrgID: org, ViewerUserID: "a-person"})
	require.NoError(t, err)
	require.NotContains(t, projectIDs(tagged), p.ID)
}

func projectIDs(ps []*core.Project) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.ID)
	}
	return out
}

func ptrTo(s string) *string { return &s }
