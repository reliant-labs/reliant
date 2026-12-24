package tools_daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// A project the user deleted stays deleted once its purge ran, though its
// folder is still on the machine and the machine keeps reporting it: the
// owner's deleted projects came back under new ids (2026-12-02) when a Mac's
// config watcher pushed snapshots for their folders after the purge.
//
// The machine's config snapshot, config delta and discovery of the folder
// create no project, the watcher is told to stop, and an explicit create at
// the folder is a project there again.
func TestDeletedProjectsFolder_IsNotRecreatedAfterItsPurge(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	userID, laptop := "dismiss-user-"+uuid.NewString(), "laptop-"+uuid.NewString()
	path := "/Users/me/src/doomed-" + uuid.NewString()
	checkout := "/Users/me/elsewhere/doomed-" + uuid.NewString()
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: laptop, UserID: userID}))
	now := time.Now().UTC()
	project := &db.Project{ID: uuid.NewString(), UserID: userID, Name: "doomed", Path: path, CreatedAt: now, UpdatedAt: now, LastActive: now}
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, project))
	require.NoError(t, rowreads.Of(repo).UpsertProjectDaemon(ctx, project.ID, laptop, checkout, nil))

	svc := newTestService(rowreads.WithRepo(repo))
	conn := &daemonConnection{userID: userID, daemonID: laptop, sendCh: make(chan *reliantv1.ServerMessage, 8), done: make(chan struct{})}
	projects := func() []*db.Project {
		t.Helper()
		rows, err := rowreads.Of(repo).ListProjects(ctx, db.ProjectFilters{UserID: userID})
		require.NoError(t, err)
		return rows
	}

	// The user deletes it; the window passes and the purge runs.
	_, err := store.ScheduleProjectDeletion(ctx, repo.ORM(), project.ID, userID, now.Add(-time.Minute), project.Decision())
	require.NoError(t, err)
	require.NoError(t, store.DeleteUserProject(ctx, repo.ORM(), project.ID, userID))

	for _, p := range []string{path, checkout} {
		_, err := svc.ensureOwnedProjectForPath(ctx, conn, p, nil)
		assert.True(t, errors.Is(err, errProjectPathDismissed), "%s: got %v", p, err)
		_, err = svc.ensureOwnedProjectForPath(ctx, conn, p, &reliantv1.DiscoveredProject{Path: p, Name: "doomed", IsGitRepo: true})
		assert.True(t, errors.Is(err, errProjectPathDismissed), "discovery of %s: got %v", p, err)
	}
	require.NoError(t, svc.persistProjectConfigSnapshot(ctx, conn, &reliantv1.ProjectConfigSnapshot{ProjectPath: checkout, DaemonTimestampUnixMs: 1}, false))
	require.NoError(t, svc.handleProjectConfigDelta(ctx, conn, &reliantv1.ProjectConfigDelta{ProjectPath: path, DaemonTimestampUnixMs: 2}))
	assert.Empty(t, projects(), "a deleted project's folder was re-created as a project")
	for _, want := range []string{checkout, path} {
		select {
		case msg := <-conn.sendCh:
			assert.Equal(t, want, msg.GetUnwatchProjectConfigs().GetProjectPath(), "the watcher still reporting the folder is told to stop")
		default:
			t.Fatalf("no unwatch sent for %s", want)
		}
	}

	// An explicit create at the folder is the user's: it clears the dismissal.
	again := &db.Project{ID: uuid.NewString(), UserID: userID, Name: "doomed", Path: path, CreatedAt: now, UpdatedAt: now, LastActive: now}
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, again))
	got, err := svc.ensureOwnedProjectForPath(ctx, conn, path, nil)
	require.NoError(t, err)
	assert.Equal(t, again.ID, got.ID)
}

// A project removed without the user deleting it (a create that failed half
// way, cleaned up) dismisses nothing: its folder is still read as new.
func TestRemovedNotDeletedProjectsFolder_IsStillDiscovered(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	userID, laptop := "dismiss-user-"+uuid.NewString(), "laptop-"+uuid.NewString()
	path := "/Users/me/src/failed-" + uuid.NewString()
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: laptop, UserID: userID}))
	now := time.Now().UTC()
	project := &db.Project{ID: uuid.NewString(), UserID: userID, Name: "failed", Path: path, CreatedAt: now, UpdatedAt: now, LastActive: now}
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, project))
	require.NoError(t, store.DeleteUserProject(ctx, repo.ORM(), project.ID, userID))

	svc := newTestService(rowreads.WithRepo(repo))
	got, err := svc.ensureOwnedProjectForPath(ctx, newTestConn(userID, laptop, nil), path, nil)
	require.NoError(t, err)
	assert.NotEqual(t, project.ID, got.ID)
	assert.Equal(t, path, got.Path)
}
