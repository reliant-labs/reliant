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
	"github.com/reliant-labs/reliant/internal/store"
)

// The repo rows the facade gave up: a repo created through Repo is read back
// by id and by path, its forge apps are recorded and listed (alone and for a
// list of projects), and deleting it takes it away.
func TestRepoRows(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := WithRepo(repo)

	project := &db.Project{ID: uuid.NewString(), Name: "p", UserID: "u1", Path: "/p-" + uuid.NewString()}
	require.NoError(t, store.InsertProject(ctx, repo.ORM(), project))
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	nested := &core.Repo{ID: uuid.NewString(), ProjectID: project.ID, Name: "api", RelativePath: "api", CreatedAt: now, UpdatedAt: now}
	require.NoError(t, r.CreateRepo(ctx, nested))

	got, err := r.GetRepo(ctx, nested.ID)
	require.NoError(t, err)
	require.Equal(t, "api", got.Name)
	got, err = r.GetRepoByProjectAndPath(ctx, project.ID, "api")
	require.NoError(t, err)
	require.Equal(t, nested.ID, got.ID)

	require.NoError(t, r.SetRepoForgeApps(ctx, nested.ID, []core.RepoForgeApp{{RepoID: nested.ID, Subpath: "", Name: "api"}}, true))
	apps, err := r.ListRepoForgeAppsByProject(ctx, project.ID)
	require.NoError(t, err)
	require.Equal(t, []core.RepoForgeApp{{RepoID: nested.ID, Subpath: "", Name: "api"}}, apps)
	apps, err = r.ListRepoForgeAppsByProjects(ctx, []string{project.ID})
	require.NoError(t, err)
	require.Len(t, apps, 1)
	holding, err := r.ListReposHoldingForgeApp(ctx, "api", []string{project.ID})
	require.NoError(t, err)
	require.Len(t, holding, 1)
	require.Equal(t, nested.ID, holding[0].ID)
	all, err := r.ListReposByProjects(ctx, []string{project.ID})
	require.NoError(t, err)
	require.Len(t, all, 1)

	require.NoError(t, r.DeleteRepo(ctx, nested.ID))
	_, err = r.GetRepo(ctx, nested.ID)
	require.Error(t, err)
}

// The repo rows keep the facade's guards: an empty id or project is refused
// before any query, and a handle with no database fails reads and writes alike.
func TestRepoRowsGuards(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := Of(repo)

	require.EqualError(t, r.CreateRepo(ctx, nil), "repo cannot be nil")
	require.EqualError(t, r.CreateRepo(ctx, &core.Repo{ProjectID: "p"}), "repo ID cannot be empty")
	require.EqualError(t, r.CreateRepo(ctx, &core.Repo{ID: "r"}), "repo project_id cannot be empty")
	_, err := r.GetRepo(ctx, "")
	require.EqualError(t, err, "repo ID cannot be empty")
	_, err = r.GetRepoByProjectAndPath(ctx, "", "api")
	require.EqualError(t, err, "project ID cannot be empty")
	require.EqualError(t, r.DeleteRepo(ctx, ""), "repo ID cannot be empty")
	require.EqualError(t, r.SetRepoForgeApps(ctx, "", nil, true), "repo ID cannot be empty")
	_, err = r.ListRepoForgeAppsByProject(ctx, "")
	require.EqualError(t, err, "project ID cannot be empty")

	require.ErrorIs(t, Reads{}.CreateRepo(ctx, &core.Repo{ID: "r", ProjectID: "p"}), ErrNoDatabase)
	require.ErrorIs(t, Reads{}.SetRepoForgeApps(ctx, "r", nil, true), ErrNoDatabase)
	_, err = Reads{}.ListReposHoldingForgeApp(ctx, "api", []string{"p"})
	require.ErrorIs(t, err, ErrNoDatabase)
}
