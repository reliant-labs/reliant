// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// The project rows the facade gave up: a project created through Repo is
// found by path, listed, updated, touched, named by forge and deleted.
func TestProjectRows(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := WithRepo(repo)

	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	user := "u-" + uuid.NewString()
	p := &db.Project{ID: uuid.NewString(), Name: "p", UserID: user, Path: "/p-" + uuid.NewString(), CreatedAt: now, UpdatedAt: now, LastActive: now}
	require.NoError(t, r.CreateProject(ctx, p))

	got, err := r.GetProjectByPathAndUser(ctx, p.Path, user)
	require.NoError(t, err)
	require.Equal(t, p.ID, got.ID)
	byID, err := r.ListProjectsByIDs(ctx, []string{p.ID, "no-such-project"})
	require.NoError(t, err)
	require.Len(t, byID, 1)
	listed, err := r.ListProjects(ctx, core.ProjectFilters{UserID: user})
	require.NoError(t, err)
	require.Len(t, listed, 1)

	got.Name = "renamed"
	require.NoError(t, r.UpdateProject(ctx, got, user))
	require.NoError(t, r.TouchProject(ctx, p.ID, user))
	changed, err := r.SetProjectForgeName(ctx, p.ID, user, "forge-name")
	require.NoError(t, err)
	require.True(t, changed)
	got, err = r.GetProject(ctx, p.ID)
	require.NoError(t, err)
	require.Equal(t, "renamed", got.Name)

	require.NoError(t, r.DeleteProject(ctx, p.ID, user))
	listed, err = r.ListProjects(ctx, core.ProjectFilters{UserID: user})
	require.NoError(t, err)
	require.Empty(t, listed)
}

// The checkout rows: a chosen checkout is recorded and listed, an observed
// one only while its project is in the machine's scope, and a removed one is
// gone.
func TestProjectDaemonRows(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := WithRepo(repo)

	org := "org-" + uuid.NewString()
	p := &db.Project{ID: uuid.NewString(), Name: "p", UserID: "u1", OrgID: &org, Path: "/p-" + uuid.NewString()}
	require.NoError(t, r.CreateProject(ctx, p))

	require.NoError(t, r.UpsertProjectDaemon(ctx, p.ID, "chosen", "/srv/p", nil))
	other := &core.OrgScope{OrgID: "another-org"}
	recorded, err := r.RecordObservedProjectDaemonInScope(ctx, p.ID, "observed", "/srv/p", nil, other)
	require.NoError(t, err)
	require.False(t, recorded, "a project outside the machine's scope is not recorded on it")
	recorded, err = r.RecordObservedProjectDaemonInScope(ctx, p.ID, "observed", "/srv/p", nil, &core.OrgScope{OrgID: org})
	require.NoError(t, err)
	require.True(t, recorded)

	rows, err := r.ListProjectDaemonsForProject(ctx, p.ID)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	all, err := r.ListProjectDaemonsForProjects(ctx, []string{p.ID})
	require.NoError(t, err)
	require.Len(t, all, 2)

	require.NoError(t, r.DeleteProjectDaemon(ctx, p.ID, "observed"))
	rows, err = r.ListProjectDaemonsForProject(ctx, p.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "chosen", rows[0].DaemonID)
}

// A checkout write made inside a caller's transaction joins it: when the
// caller rolls back, nothing was recorded.
func TestProjectDaemonWritesJoinTheCallersTransaction(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := WithRepo(repo)

	p := &db.Project{ID: uuid.NewString(), Name: "p", UserID: "u1", Path: "/p-" + uuid.NewString()}
	require.NoError(t, r.CreateProject(ctx, p))

	rollback := errors.New("roll back")
	err := repo.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		require.NoError(t, r.UpsertProjectDaemon(ctx, p.ID, "d1", "/srv/p", nil))
		recorded, err := r.RecordObservedProjectDaemonInScope(ctx, p.ID, "d2", "/srv/p", nil, nil)
		require.NoError(t, err)
		require.True(t, recorded)
		require.NoError(t, r.UpsertQueuedProjectDaemon(ctx, p.ID, "d3", "/srv/p", nil, uuid.NewString(), nil))
		return rollback
	})
	require.ErrorIs(t, err, rollback)

	rows, err := r.ListProjectDaemonsForProject(ctx, p.ID)
	require.NoError(t, err)
	require.Empty(t, rows, "every checkout write rolled back with the caller's transaction")
}

// The guards of the facade methods they replaced: an empty key is refused
// before any query, and a handle with no database fails every call.
func TestProjectRowsGuards(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := Of(repo)

	require.EqualError(t, r.CreateProject(ctx, nil), "project cannot be nil")
	require.EqualError(t, r.CreateProject(ctx, &db.Project{ID: "p", Name: "p"}), "project path cannot be empty")
	_, err := r.GetProjectByPathAndUser(ctx, "/p", "")
	require.EqualError(t, err, "user ID cannot be empty")
	_, err = r.SetProjectForgeName(ctx, "p", "u", " ")
	require.EqualError(t, err, "forge project name cannot be empty")
	require.EqualError(t, r.UpsertProjectDaemon(ctx, "p", "", "/p", nil), "daemon ID cannot be empty")
	require.EqualError(t, r.UpsertQueuedProjectDaemon(ctx, "p", "d", "/p", nil, "", nil), "request ID cannot be empty for a queued clone")
	_, err = r.MarkProjectDaemonInstalledInScope(ctx, "", "d", nil)
	require.EqualError(t, err, "project ID and daemon ID cannot be empty")
	_, err = r.RecordFailedProjectDaemonRestoreInScope(ctx, "p", "d", "", nil, "boom", nil)
	require.EqualError(t, err, "project ID, daemon ID and path cannot be empty")

	none := Reads{}
	require.ErrorIs(t, none.CreateProject(ctx, &db.Project{}), ErrNoDatabase)
	require.ErrorIs(t, none.AssignUnassignedOrg(ctx, "u", "o"), ErrNoDatabase)
	require.ErrorIs(t, none.DeleteProject(ctx, "p", "u"), ErrNoDatabase)
	_, err = none.EnsureGeneralChatProject(ctx, "u", "o")
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = none.ListProjectDaemonsForProjects(ctx, nil)
	require.ErrorIs(t, err, ErrNoDatabase)
}
