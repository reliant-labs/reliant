// Copyright (c) 2025 Reliant Labs
package worktree

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/machinewake"
	"github.com/reliant-labs/reliant/internal/projectcheckout"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/toolexec/toolexectest"
)

// adoptTestDaemonRouter serves canned repo.discover results so tests can
// simulate a filesystem that has repos the registry doesn't know about.
type adoptTestDaemonRouter struct {
	toolexectest.Stub
	discovered    []map[string]any
	discoverErr   error
	discoverCalls int
	// discoverOn is the daemon each repo.discover was pinned to ("" for
	// default resolution).
	discoverOn []string
}

func (r *adoptTestDaemonRouter) SendDaemonCommandToDaemon(ctx context.Context, userID, daemonID string, commandType string, payload []byte, timeoutMs int32) ([]byte, error) {
	if commandType == "repo.discover" {
		return r.discover(daemonID)
	}
	return r.Stub.SendDaemonCommandToDaemon(ctx, userID, daemonID, commandType, payload, timeoutMs)
}

func (r *adoptTestDaemonRouter) SendDaemonCommand(ctx context.Context, userID, commandType string, payload []byte, timeoutMs int32) ([]byte, error) {
	if commandType == "repo.discover" {
		return r.discover("")
	}
	return r.Stub.SendDaemonCommand(ctx, userID, commandType, payload, timeoutMs)
}

func (r *adoptTestDaemonRouter) discover(daemonID string) ([]byte, error) {
	r.discoverCalls++
	r.discoverOn = append(r.discoverOn, daemonID)
	if r.discoverErr != nil {
		return nil, r.discoverErr
	}
	return json.Marshal(map[string]any{"discovered": r.discovered})
}

// adoptCheckout is the project's checkout on the placed machine, which is not
// where the project was created (newAdoptTestProject's Path).
const adoptCheckout = "/home/workspace/projects/adopt-test"

// placeOn is a placement that names daemonID, with the project's checkout
// there.
func placeOn(daemonID string) func() (placed, error) {
	return func() (placed, error) {
		return placed{
			machine:  machinewake.Target{DaemonID: daemonID},
			checkout: projectcheckout.Target{DaemonID: daemonID, Path: adoptCheckout},
		}, nil
	}
}

func newAdoptTestProject(t *testing.T, repo *db.TestDB) *db.Project {
	t.Helper()
	now := time.Now().UTC()
	project := &db.Project{
		ID:         uuid.New().String(),
		UserID:     "user-" + uuid.New().String(),
		Name:       "adopt-test",
		Path:       "/Users/creator/adopt-test",
		IsGitRepo:  false,
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
	}
	require.NoError(t, rowreads.Of(repo).CreateProject(context.Background(), project))
	return project
}

// TestListProjectReposAdoptsUnregisteredRepos pins the self-heal: a repo that
// exists on disk (e.g. manual `git init` in the workspace terminal) but has no
// registry row is adopted at the gate instead of failing the precondition.
func TestListProjectReposAdoptsUnregisteredRepos(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	project := newAdoptTestProject(t, repo)
	router := &adoptTestDaemonRouter{
		discovered: []map[string]any{{"relative_path": "", "name": "adopt-test"}},
	}
	s := newWorktreeService(t, rowreads.WithRepo(repo), router)

	repos, err := s.listProjectRepos(ctx, project.UserID, project, placeOn("test-daemon-id"))
	require.NoError(t, err)
	require.Len(t, repos, 1)
	assert.Equal(t, "", repos[0].RelativePath)

	// The adoption persisted: registry row exists and IsGitRepo trued up.
	persisted, err := store.ListReposByProject(ctx, repo.ORM(), project.ID)
	require.NoError(t, err)
	require.Len(t, persisted, 1)
	updated, err := store.GetProject(ctx, repo.ORM(), project.ID)
	require.NoError(t, err)
	assert.True(t, updated.IsGitRepo)

	// Second call is served from the registry — no rediscovery, no duplicates.
	repos, err = s.listProjectRepos(ctx, project.UserID, project, placeOn("test-daemon-id"))
	require.NoError(t, err)
	assert.Len(t, repos, 1)
	assert.Equal(t, 1, router.discoverCalls)
}

// TestListProjectReposStillFailsWhenNothingOnDisk pins that the precondition
// error survives when the daemon confirms there is genuinely no repo.
func TestListProjectReposStillFailsWhenNothingOnDisk(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	project := newAdoptTestProject(t, repo)
	router := &adoptTestDaemonRouter{discovered: nil}
	s := newWorktreeService(t, rowreads.WithRepo(repo), router)

	_, err := s.listProjectRepos(ctx, project.UserID, project, placeOn("test-daemon-id"))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	assert.Contains(t, svcerr.ToConnect(err).Message(), "no git repository found in /home/workspace/projects/adopt-test")
	assert.Equal(t, 1, router.discoverCalls)
}

// TestListProjectReposAdoptsFromThePlacementMachine pins the prod failure on
// a cloud-cloned project: its repos were never registered, and adoption asked
// the user's DEFAULT daemon — a connected laptop is preferred — which has no
// checkout at the cloud path, so a real git repo was refused as "project has
// no git repos". Adoption must ask the machine the worktree is placed on.
func TestListProjectReposAdoptsFromThePlacementMachine(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	project := newAdoptTestProject(t, repo)
	router := &adoptTestDaemonRouter{
		discovered: []map[string]any{{"relative_path": "", "name": "adopt-test"}},
	}
	s := newWorktreeService(t, rowreads.WithRepo(repo), router)

	repos, err := s.listProjectRepos(ctx, project.UserID, project, placeOn("cloud-machine"))
	require.NoError(t, err)
	require.Len(t, repos, 1)
	assert.Equal(t, []string{"cloud-machine"}, router.discoverOn)
}

// TestListProjectReposPlacesOnlyWhenTheRegistryIsEmpty pins that a project
// with registered repos reaches no machine at the gate (ImportWorktree relies
// on it: nothing reaches the daemon before confirm_move).
func TestListProjectReposPlacesOnlyWhenTheRegistryIsEmpty(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	project := newAdoptTestProject(t, repo)
	router := &adoptTestDaemonRouter{
		discovered: []map[string]any{{"relative_path": "", "name": "adopt-test"}},
	}
	s := newWorktreeService(t, rowreads.WithRepo(repo), router)
	_, err := s.listProjectRepos(ctx, project.UserID, project, placeOn("m"))
	require.NoError(t, err)

	repos, err := s.listProjectRepos(ctx, project.UserID, project, func() (placed, error) {
		t.Fatal("placement must not run when the registry has repos")
		return placed{}, nil
	})
	require.NoError(t, err)
	assert.Len(t, repos, 1)
	assert.Equal(t, 1, router.discoverCalls)
}

// TestWorkspaceReposRegistersANestedRepoClonedLater pins the fix for the
// prod report: a repository cloned into a multi-repo project after it was
// created (landing-page beside reliant and forge) was in no workspace. A
// create asks the machine it is placed on and registers it; an empty registry
// is still adopted with one discover, not two.
func TestWorkspaceReposRegistersANestedRepoClonedLater(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	project := newAdoptTestProject(t, repo)
	now := time.Now().UTC()
	for _, rel := range []string{"forge", "reliant"} {
		require.NoError(t, rowreads.Of(repo).CreateRepo(ctx, &core.Repo{ID: uuid.NewString(), ProjectID: project.ID, Name: rel, RelativePath: rel, CreatedAt: now, UpdatedAt: now}))
	}
	router := &adoptTestDaemonRouter{discovered: []map[string]any{
		{"relative_path": "forge", "name": "forge"},
		{"relative_path": "landing-page", "name": "landing-page"},
		{"relative_path": "reliant", "name": "reliant"},
	}}
	s := newWorktreeService(t, rowreads.WithRepo(repo), router)
	target, err := placeOn("cloud-machine")()
	require.NoError(t, err)

	repos, err := s.workspaceRepos(ctx, project.UserID, project, target)
	require.NoError(t, err)
	var rels []string
	for _, r := range repos {
		rels = append(rels, r.RelativePath)
	}
	assert.ElementsMatch(t, []string{"forge", "reliant", "landing-page"}, rels)
	assert.Equal(t, []string{"cloud-machine"}, router.discoverOn)

	persisted, err := store.ListReposByProject(ctx, repo.ORM(), project.ID)
	require.NoError(t, err)
	assert.Len(t, persisted, 3)

	// An empty registry: adoption's discover is the only one.
	empty := newAdoptTestProject(t, repo)
	adoptRouter := &adoptTestDaemonRouter{discovered: []map[string]any{{"relative_path": "api"}, {"relative_path": "web"}}}
	s = newWorktreeService(t, rowreads.WithRepo(repo), adoptRouter)
	repos, err = s.workspaceRepos(ctx, empty.UserID, empty, target)
	require.NoError(t, err)
	assert.Len(t, repos, 2)
	assert.Equal(t, 1, adoptRouter.discoverCalls)
}

// TestListProjectReposNeverBlamesTheProjectForAnUnreachableMachine pins the
// error contract: "no git repository" is said only when the machine looked
// and found none. A machine that could not answer, or that has no project
// folder, says that instead.
func TestListProjectReposNeverBlamesTheProjectForAnUnreachableMachine(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		err      error
		code     connect.Code
		contains string
	}{
		{
			name:     "folder missing on the machine",
			err:      toolexec.DaemonReportedFailure("repo.discover", "repo discovery failed: project path: stat /home/workspace/projects/adopt-test: no such file or directory"),
			code:     connect.CodeFailedPrecondition,
			contains: "does not exist on the machine",
		},
		{
			name:     "machine unreachable",
			err:      errors.New("daemon command repo.discover: nats: timeout"),
			code:     connect.CodeUnavailable,
			contains: "could not check /home/workspace/projects/adopt-test for git repositories",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo, cleanup := db.SetupTestDB(t)
			defer cleanup()

			project := newAdoptTestProject(t, repo)
			router := &adoptTestDaemonRouter{discoverErr: tc.err}
			s := newWorktreeService(t, rowreads.WithRepo(repo), router)

			_, err := s.listProjectRepos(context.Background(), project.UserID, project, placeOn("m"))
			require.Error(t, err)
			assert.Equal(t, tc.code, svcerr.Code(err))
			msg := svcerr.ToConnect(err).Message()
			assert.Contains(t, msg, tc.contains)
			assert.NotContains(t, msg, "no git repo")
		})
	}
}
