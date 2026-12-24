// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/temporal"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

const activityDefaultDaemon = "daemon-default"

// activityOwnedDaemons are the machines the fixture's user owns. A selector
// naming any other id resolves to not-found, as the real router's
// ownership-checked resolution does.
var activityOwnedDaemons = map[string]bool{activityDefaultDaemon: true, "daemon-b": true}

// placementRecordingRouter records the daemon each worktree command reached.
// The embedded interface is nil: a method the activities are not expected to
// call panics rather than quietly succeeding.
type placementRecordingRouter struct {
	toolexec.DaemonRouter

	mu      sync.Mutex
	targets map[string][]string
	// noCheckout is a machine that has none of the project's repositories.
	noCheckout bool
}

func (r *placementRecordingRouter) ResolveDaemonID(context.Context, string) (string, error) {
	return activityDefaultDaemon, nil
}

// ResolveDaemonIDForSelector is the only way toolexec.ResolveDaemonIDForSelector
// resolves a non-nil selector: an id is never echoed back unverified.
func (r *placementRecordingRouter) ResolveDaemonIDForSelector(_ context.Context, _ string, selector *toolexec.DaemonSelector) (string, error) {
	if selector != nil && activityOwnedDaemons[selector.ID] {
		return selector.ID, nil
	}
	return "", fmt.Errorf("no daemon available: the machine this request asked for is not connected")
}

func (r *placementRecordingRouter) SendDaemonCommand(_ context.Context, _ string, commandType string, _ []byte, _ int32) ([]byte, error) {
	return r.deliver(activityDefaultDaemon, commandType)
}

func (r *placementRecordingRouter) SendDaemonCommandToDaemon(_ context.Context, _, daemonID, commandType string, _ []byte, _ int32) ([]byte, error) {
	return r.deliver(daemonID, commandType)
}

func (r *placementRecordingRouter) deliver(daemonID, commandType string) ([]byte, error) {
	r.mu.Lock()
	if r.targets == nil {
		r.targets = make(map[string][]string)
	}
	r.targets[commandType] = append(r.targets[commandType], daemonID)
	r.mu.Unlock()

	switch {
	case r.noCheckout && commandType == "worktree.create":
		return json.Marshal(map[string]any{"error": "failed to seed initial commit: not a git repository: /home/u/projects/p"})
	case r.noCheckout && commandType == "worktree.validate_path":
		return json.Marshal(map[string]any{"exists": false, "error": "not_found"})
	}
	switch commandType {
	case "worktree.create":
		return json.Marshal(map[string]any{"success": true, "worktree_path": "/home/u/.reliant/worktrees/p/feature"})
	case "worktree.delete_directory":
		return json.Marshal(map[string]any{"deleted": true})
	case "repo.discover":
		return json.Marshal(map[string]any{"discovered": []map[string]any{{"relative_path": "", "name": "p"}}})
	}
	return json.Marshal(map[string]any{})
}

func (r *placementRecordingRouter) daemonsFor(commandType string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.targets[commandType]...)
}

type activityPlacementFixture struct {
	repo      *db.TestDB
	router    *placementRecordingRouter
	projectID string
	userID    string
}

func newActivityPlacementFixture(t *testing.T) *activityPlacementFixture {
	t.Helper()
	f := newUnregisteredActivityPlacementFixture(t)
	now := time.Now().UTC()
	require.NoError(t, rowreads.Of(f.repo).CreateRepo(context.Background(), &core.Repo{
		ID: uuid.NewString(), ProjectID: f.projectID, Name: "root", RelativePath: "",
		CreatedAt: now, UpdatedAt: now,
	}))
	return f
}

// newUnregisteredActivityPlacementFixture is a project with no repo rows: one
// cloned onto a cloud machine, whose checkout the registry never recorded.
func newUnregisteredActivityPlacementFixture(t *testing.T) *activityPlacementFixture {
	t.Helper()
	f := &activityPlacementFixture{
		repo:      setupTestRepo(t),
		router:    &placementRecordingRouter{},
		projectID: uuid.NewString(),
		userID:    "test-user",
	}
	now := time.Now().UTC()
	ctx := context.Background()
	require.NoError(t, rowreads.Of(f.repo).CreateProject(ctx, &db.Project{
		ID: f.projectID, Name: "P", Path: "/home/u/projects/p", UserID: f.userID,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	// The project is checked out on each machine the user owns, as create,
	// clone and reconcile record it: a call's directory is its machine's own
	// checkout.
	for id := range activityOwnedDaemons {
		f.installOn(t, id, "/home/u/projects/p")
	}
	return f
}

// installOn records the project as checked out at path on daemonID, a
// machine of the fixture's user.
func (f *activityPlacementFixture) installOn(t *testing.T, daemonID, path string) {
	t.Helper()
	ctx := context.Background()
	if d, err := store.GetDaemon(ctx, f.repo.ORM(), daemonID); err != nil || d == nil {
		require.NoError(t, rowreads.Of(f.repo).UpsertDaemon(ctx, &db.Daemon{ID: daemonID, UserID: f.userID}))
	}
	require.NoError(t, rowreads.Of(f.repo).UpsertProjectDaemon(ctx, f.projectID, daemonID, path, nil))
}

func (f *activityPlacementFixture) worktree(t *testing.T, name, ownerDaemonID string) string {
	t.Helper()
	now := time.Now().UTC()
	wt := &core.Worktree{
		ID: uuid.NewString(), Name: name, Path: "/home/u/.reliant/worktrees/p/" + name,
		Branch: name, ProjectID: f.projectID, Status: 1,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}
	if ownerDaemonID != "" {
		wt.DaemonID = &ownerDaemonID
	}
	require.NoError(t, rowreads.Of(f.repo).CreateWorktree(context.Background(), wt))
	return wt.ID
}

func (f *activityPlacementFixture) chat(t *testing.T, worktreeID string) string {
	t.Helper()
	now := time.Now().UTC()
	c := &db.Chat{
		ID: uuid.NewString(), ProjectID: f.projectID, UserID: f.userID,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}
	if worktreeID != "" {
		c.WorktreeID = &worktreeID
	}
	require.NoError(t, rowreads.Of(f.repo).CreateChat(context.Background(), c))
	return c.ID
}

func (f *activityPlacementFixture) createWorktree(t *testing.T, chatID string, selector *types.DaemonSelector) *db.Worktree {
	t.Helper()
	activity := NewCreateWorktreeActivity(rowreads.WithRepo(f.repo), workspaceRowsOf(f.repo), f.router)
	out, err := activity.Execute(context.Background(), ActivityInput{
		Runtime: types.RuntimeContext{ChatID: chatID, DaemonSelector: selector},
		Node: &reliantv1.Node{
			Type: "create_worktree",
			Args: &reliantv1.Node_CreateWorktree{CreateWorktree: &reliantv1.CreateWorktreeArgs{
				Name: &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: "candidate-" + uuid.NewString()[:8]}},
			}},
		},
	})
	require.NoError(t, err)
	stored, err := store.GetWorktree(context.Background(), f.repo.ORM(), out.Id)
	require.NoError(t, err)
	return stored
}

func assertActivityPlacedOn(t *testing.T, router *placementRecordingRouter, wt *db.Worktree, daemonID string) {
	t.Helper()
	require.NotNil(t, wt.DaemonID, "worktree must record its owning daemon, or the tools of the chat that uses it route elsewhere")
	assert.Equal(t, daemonID, *wt.DaemonID)
	creates := router.daemonsFor("worktree.create")
	require.NotEmpty(t, creates)
	for _, got := range creates {
		assert.Equal(t, daemonID, got, "a checkout was created on the wrong machine")
	}
}

// TestCreateWorktreeActivity_PlacesOnRunDaemon: a create_worktree node runs in
// a workflow whose tools execute on machine B (its session/workflow daemon), so
// the worktree it creates must be on B — the run's next steps work inside it.
// Before the fix every command went to the user's default machine and the row
// recorded no owner at all.
func TestCreateWorktreeActivity_PlacesOnRunDaemon(t *testing.T) {
	t.Parallel()

	f := newActivityPlacementFixture(t)
	chatID := f.chat(t, "")

	wt := f.createWorktree(t, chatID, &types.DaemonSelector{ID: "daemon-b"})

	assertActivityPlacedOn(t, f.router, wt, "daemon-b")
}

// TestCreateWorktreeActivity_PlacesOnChatWorktreeOwner: with no run-level
// daemon, a chat inside an owned worktree runs its tools on that worktree's
// machine (toolDaemonSelector), so that is where the new worktree goes.
func TestCreateWorktreeActivity_PlacesOnChatWorktreeOwner(t *testing.T) {
	t.Parallel()

	f := newActivityPlacementFixture(t)
	chatID := f.chat(t, f.worktree(t, "feature", "daemon-b"))

	wt := f.createWorktree(t, chatID, nil)

	assertActivityPlacedOn(t, f.router, wt, "daemon-b")
}

// TestCreateWorktreeActivity_AdoptsReposFromThePlacedMachine: a project whose
// repos were never registered is adopted from the machine the worktree goes
// on. Asking the user's default machine instead found no checkout there and
// failed the node with "project has no git repos" for a real repo.
func TestCreateWorktreeActivity_AdoptsReposFromThePlacedMachine(t *testing.T) {
	t.Parallel()

	f := newUnregisteredActivityPlacementFixture(t)
	chatID := f.chat(t, "")

	wt := f.createWorktree(t, chatID, &types.DaemonSelector{ID: "daemon-b"})

	assert.Equal(t, []string{"daemon-b"}, f.router.daemonsFor("repo.discover"))
	assertActivityPlacedOn(t, f.router, wt, "daemon-b")
	repos, err := store.ListReposByProject(context.Background(), f.repo.ORM(), f.projectID)
	require.NoError(t, err)
	assert.Len(t, repos, 1)
}

// TestCreateWorktreeActivity_NoDaemonContextRecordsDefault: with nothing to
// follow, the default machine is resolved ONCE, every checkout lands there, and
// the row records it.
func TestCreateWorktreeActivity_NoDaemonContextRecordsDefault(t *testing.T) {
	t.Parallel()

	f := newActivityPlacementFixture(t)
	chatID := f.chat(t, "")

	wt := f.createWorktree(t, chatID, nil)

	assertActivityPlacedOn(t, f.router, wt, activityDefaultDaemon)
}

// TestCreateWorktreeActivity_MissingCheckoutEndsTheRun: no retry makes a clone,
// so the node fails once, with the type that ends the run instead of pausing it.
func TestCreateWorktreeActivity_MissingCheckoutEndsTheRun(t *testing.T) {
	t.Parallel()

	f := newActivityPlacementFixture(t)
	f.router.noCheckout = true
	activity := NewCreateWorktreeActivity(rowreads.WithRepo(f.repo), workspaceRowsOf(f.repo), f.router)
	_, err := activity.Execute(context.Background(), ActivityInput{
		Runtime: types.RuntimeContext{ChatID: f.chat(t, "")},
		Node: &reliantv1.Node{
			Type: "create_worktree",
			Args: &reliantv1.Node_CreateWorktree{CreateWorktree: &reliantv1.CreateWorktreeArgs{
				Name: &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: "candidate"}},
			}},
		},
	})

	var appErr *temporal.ApplicationError
	require.ErrorAs(t, err, &appErr)
	assert.Equal(t, types.StepConfigFailedErrType, appErr.Type())
	assert.True(t, appErr.NonRetryable())
	assert.Contains(t, appErr.Message(), "not checked out on this machine")
}

// TestDeleteWorktreeActivity_RoutesToOwningDaemon: a worktree's checkout exists
// only on its owner, so tearing it down anywhere else deletes nothing and
// strands it there.
func TestDeleteWorktreeActivity_RoutesToOwningDaemon(t *testing.T) {
	t.Parallel()

	f := newActivityPlacementFixture(t)
	f.worktree(t, "doomed", "daemon-b")
	chatID := f.chat(t, "")

	updates := &MockUserRefetcher{EmitUserRefetchFunc: func(context.Context, string, core.RefetchType, core.RefetchOpts) error { return nil }}
	activity := NewDeleteWorktreeActivity(rowreads.WithRepo(f.repo), workspaceRowsOf(f.repo), f.router).WithUpdates(updates)
	_, err := activity.Execute(context.Background(), DeleteWorktreeInput{ChatID: chatID, Name: "doomed"})
	require.NoError(t, err)

	assert.Equal(t, []string{"daemon-b"}, f.router.daemonsFor("worktree.delete_directory"))

	calls := updates.Calls("EmitUserRefetch")
	require.Len(t, calls, 1, "the owner's clients are told the workspace is gone")
	assert.Equal(t, f.userID, calls[0].Args[1])
	assert.Equal(t, core.RefetchWorktreeChanges, calls[0].Args[2])
	assert.Equal(t, f.projectID, *calls[0].Args[3].(core.RefetchOpts).ProjectID)
}
