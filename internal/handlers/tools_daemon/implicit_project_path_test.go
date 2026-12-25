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
)

func TestImplicitProjectRefusal(t *testing.T) {
	refused := []string{
		// The folders on the owner's cloud machine that became projects.
		"/home/workspace/.reliant/scratch/4d6e6e12/8f5f6871-b861-57c8-99ac-5bf7e2d00e00",
		"/home/workspace/.reliant/scratch/4d6e6e12/6d8fca42/pipe24",
		"/home/workspace/.reliant/worktrees/reliant-labs/engine-dogfood-46740d56",
		"/home/workspace/.cache/forgebench/slots/slot-0/taskapp",
		"/home/workspace",
		// The same kinds elsewhere.
		"/Users/me/.reliant/worktrees/app/fix-1",
		"/Users/me/Library/Caches/tool/repo",
		"/Users/me",
		"/root",
		"/var/home/me",
		"/tmp/e2e-1234",
		"/var/tmp/x",
		"/private/tmp/x",
		"/private/var/folders/xy/T/repo",
		"/",
		`C:\Users\me`,
		`C:\Users\me\.reliant\scratch\a`,
		`C:\Users\Me\AppData\Local\Temp\repo`,
		`C:\Windows\Temp\repo`,
		`C:\`,
	}
	for _, p := range refused {
		assert.NotEmpty(t, implicitProjectRefusal(p), "%s must never become a project implicitly", p)
	}
	allowed := []string{
		"/home/workspace/projects/reliant",
		"/home/workspace/projects/kvs-smoke",
		"/home/me/src/app",
		"/Users/me/src/app",
		"/Users/me/Library/Mobile Documents/app",
		"/srv/app",
		"/opt/tmp-tools/app",
		`C:\Users\me\src\app`,
		`D:\work\app`,
	}
	for _, p := range allowed {
		assert.Empty(t, implicitProjectRefusal(p), "%s is a folder a person works in", p)
	}
}

// What a machine reports from the folders Reliant and agents make for
// themselves creates no project and joins none (owner, 2026-12-15), and the
// watcher reporting one is told to stop; a person's clone still becomes a
// project, and a project made explicitly at such a folder still resolves.
func TestAgentFolders_NeverBecomeProjectsImplicitly(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	userID, machine := "implicit-user-"+uuid.NewString(), "machine-"+uuid.NewString()
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: machine, UserID: userID}))
	svc := newTestService(rowreads.WithRepo(repo))
	conn := &daemonConnection{userID: userID, daemonID: machine, sendCh: make(chan *reliantv1.ServerMessage, 16), done: make(chan struct{})}
	projects := func() []*db.Project {
		t.Helper()
		rows, err := rowreads.Of(repo).ListProjects(ctx, db.ProjectFilters{UserID: userID})
		require.NoError(t, err)
		return rows
	}
	unwatched := func(want string) {
		t.Helper()
		select {
		case msg := <-conn.sendCh:
			assert.Equal(t, want, msg.GetUnwatchProjectConfigs().GetProjectPath(), "the watcher reporting %s is told to stop", want)
		default:
			t.Fatalf("no unwatch sent for %s", want)
		}
	}

	// The user's project of a repository, on another machine.
	const remote = "git@github.com:acme/app.git"
	now := time.Now().UTC()
	remoteURL := remote
	existing := &db.Project{ID: uuid.NewString(), UserID: userID, Name: "app", Path: "/Users/me/src/app",
		RemoteURL: &remoteURL, CreatedAt: now, UpdatedAt: now, LastActive: now}
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, existing))

	scratch := "/home/workspace/.reliant/scratch/chat-1/agent-1"
	worktree := "/home/workspace/.reliant/worktrees/app/fix-1"
	cache := "/home/workspace/.cache/bench/slot-0/app"
	home := "/home/workspace"
	for _, p := range []string{scratch, worktree, cache, home} {
		// The daemon's working-directory discovery, a clone of the user's
		// repository among them: neither created nor joined.
		_, err := svc.ensureOwnedProjectForPath(ctx, conn, p,
			&reliantv1.DiscoveredProject{Path: p, Name: "app", IsGitRepo: true, RemoteUrl: remote})
		assert.True(t, errors.Is(err, errNotAnImplicitProject), "discovery of %s: got %v", p, err)
		// A config watcher's snapshot and delta.
		require.NoError(t, svc.persistProjectConfigSnapshot(ctx, conn, &reliantv1.ProjectConfigSnapshot{ProjectPath: p, DaemonTimestampUnixMs: 1}, false))
		unwatched(p)
		require.NoError(t, svc.handleProjectConfigDelta(ctx, conn, &reliantv1.ProjectConfigDelta{ProjectPath: p, DaemonTimestampUnixMs: 2}))
		unwatched(p)
	}
	require.NoError(t, svc.handleProjectDiscovery(ctx, conn, &reliantv1.ProjectDiscovery{Projects: []*reliantv1.DiscoveredProject{
		{Path: scratch, Name: "agent-1", IsGitRepo: true},
	}}))
	select {
	case msg := <-conn.sendCh:
		t.Fatalf("a refused discovery asked the machine for its config: %v", msg)
	default:
	}
	got := projects()
	require.Len(t, got, 1, "an agent's folder became a project")
	assert.Equal(t, existing.ID, got[0].ID)
	checkouts, err := rowreads.Of(repo).ListProjectDaemonsForProject(ctx, existing.ID)
	require.NoError(t, err)
	assert.Empty(t, checkouts, "an agent's clone was recorded as the machine's checkout of the project")

	// A person's clone of a new repository, where people work, still
	// becomes a project.
	clone := "/home/workspace/projects/widgets"
	made, err := svc.ensureOwnedProjectForPath(ctx, conn, clone,
		&reliantv1.DiscoveredProject{Path: clone, Name: "widgets", IsGitRepo: true, RemoteUrl: "git@github.com:acme/widgets.git"})
	require.NoError(t, err)
	assert.Equal(t, clone, made.Path)

	// A project made explicitly at a scratch folder (CreateProject) is the
	// user's: the machine's reports of it resolve to it.
	explicit := &db.Project{ID: uuid.NewString(), UserID: userID, Name: "qw", Path: scratch + "/qw", CreatedAt: now, UpdatedAt: now, LastActive: now}
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, explicit))
	resolved, err := svc.ensureOwnedProjectForPath(ctx, conn, explicit.Path, nil)
	require.NoError(t, err)
	assert.Equal(t, explicit.ID, resolved.ID)
	assert.Len(t, projects(), 3)
}
