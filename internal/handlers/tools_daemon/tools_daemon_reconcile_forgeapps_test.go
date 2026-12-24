// Copyright (c) 2025 Reliant Labs
package tools_daemon

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/rowreads"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectfacts"
	"github.com/reliant-labs/reliant/internal/store"
)

// A machine connecting refreshes the forge apps of each checkout its
// reconcile probe finds, from the same repo.discover: no extra round trip. A
// daemon older than the forge-app walk reports none, which is unknown and
// writes nothing.
func TestReconcileProjectDaemonsRecordsForgeAppsOnConnect(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	const userID = "reconcile-forgeapps-user"
	daemonID := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: daemonID, UserID: userID}))

	now := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC) // fixed: read from no clock
	newer := &db.Project{ID: uuid.NewString(), UserID: userID, Name: "newer",
		Path: "/tmp/newer-" + uuid.NewString(), CreatedAt: now, UpdatedAt: now, LastActive: now}
	older := &db.Project{ID: uuid.NewString(), UserID: userID, Name: "older",
		Path: "/tmp/older-" + uuid.NewString(), CreatedAt: now, UpdatedAt: now, LastActive: now}
	for _, p := range []*db.Project{newer, older} {
		require.NoError(t, rowreads.Of(repo).CreateProject(ctx, p))
		require.NoError(t, rowreads.Of(repo).CreateRepo(ctx, &core.Repo{ID: uuid.NewString(), ProjectID: p.ID, Name: "api",
			RelativePath: "api", CreatedAt: now, UpdatedAt: now}))
	}

	scan, ok := projectfacts.ParseForgeApps([]byte(`{"forge_apps_scanned": true,
	  "discovered": [{"relative_path": "api", "forge_apps": [{"subpath": "", "name": "api"}]}]}`))
	require.True(t, ok)
	check := func(_ context.Context, path string) (projectPathState, error) {
		if path == newer.Path {
			return projectPathState{Exists: true, ForgeApps: scan, ForgeAppsKnown: true}, nil
		}
		// An old daemon: the path is there, its forge apps are unknown.
		return projectPathState{Exists: true}, nil
	}

	_, _, err := reconcileProjectDaemons(ctx, reconcileStore{rowreads.WithRepo(repo), store.NewProjectDaemonDetachmentExtStore(repo.ORM()), store.NewProjectExtStore(repo.ORM()), store.NewProjectDaemonExtStore(repo.ORM())}, daemonID, userID, nil, "", check)
	require.NoError(t, err)

	apps, err := rowreads.Of(repo).ListRepoForgeAppsByProject(ctx, newer.ID)
	require.NoError(t, err)
	require.Len(t, apps, 1)
	require.Equal(t, "api", apps[0].Name)
	repos, err := store.ListReposByProject(ctx, repo.ORM(), newer.ID)
	require.NoError(t, err)
	require.NotNil(t, repos[0].ForgeAppsScannedAt)

	apps, err = rowreads.Of(repo).ListRepoForgeAppsByProject(ctx, older.ID)
	require.NoError(t, err)
	require.Empty(t, apps)
	repos, err = store.ListReposByProject(ctx, repo.ORM(), older.ID)
	require.NoError(t, err)
	require.Nil(t, repos[0].ForgeAppsScannedAt, "an old daemon leaves the apps unknown")
}
