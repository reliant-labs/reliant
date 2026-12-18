// Copyright (c) 2025 Reliant Labs
package worktree

import (
	"context"
	"testing"

	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
)

func createNamed(ctx context.Context, svc *Service, projectID, name, branch string, force bool) (*connect.Response[reliantv1.CreateWorktreeResponse], error) {
	return svc.CreateWorktree(ctx, connect.NewRequest(&reliantv1.CreateWorktreeRequest{
		ProjectId: projectID, Name: name, Branch: branch, Force: force,
	}))
}

func TestCreateWorktree_NameRule(t *testing.T) {
	t.Parallel()

	repo := db.NewTestRepo(t)
	svc := newWorktreeService(t, rowreads.WithRepo(repo), &blockingWorktreeDaemonRouter{})
	userID := uuid.New().String()
	projectID := seedWorktreeProject(t, repo, userID)
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, userID)

	first, err := createNamed(ctx, svc, projectID, "feat", "feat-1", false)
	require.NoError(t, err)
	awaitWorktreeStatus(t, rowreads.WithRepo(repo), first.Msg.Worktree.Id, reliantv1.WorktreeStatus_WORKTREE_STATUS_ACTIVE)

	// A live row holds the name: AlreadyExists, not a raw constraint error.
	_, err = createNamed(ctx, svc, projectID, "feat", "feat-2", false)
	require.Error(t, err)
	assert.Equal(t, connect.CodeAlreadyExists, svcerr.Code(err))
	assert.Contains(t, err.Error(), "already exists")

	// Archiving releases it; the old branch stays off limits, force or not.
	require.NoError(t, rowreads.Of(repo).ArchiveWorktree(ctx, first.Msg.Worktree.Id))
	for _, force := range []bool{false, true} {
		_, err = createNamed(ctx, svc, projectID, "feat", "feat-1", force)
		require.Error(t, err, "force=%v", force)
		assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
		assert.Contains(t, err.Error(), "pass a different branch")
	}
	second, err := createNamed(ctx, svc, projectID, "feat", "feat-2", false)
	require.NoError(t, err)
	awaitWorktreeStatus(t, rowreads.WithRepo(repo), second.Msg.Worktree.Id, reliantv1.WorktreeStatus_WORKTREE_STATUS_ACTIVE)
}

func TestUnarchiveWorktree_RefusesWhenTheNameIsTaken(t *testing.T) {
	testkit.Slow(t, "runs git against a real repository through the handler")
	t.Parallel()

	repo := db.NewTestRepo(t)
	svc := newWorktreeService(t, rowreads.WithRepo(repo), &blockingWorktreeDaemonRouter{})
	userID := uuid.New().String()
	projectID := seedWorktreeProject(t, repo, userID)
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, userID)

	old, err := createNamed(ctx, svc, projectID, "feat", "feat-1", false)
	require.NoError(t, err)
	awaitWorktreeStatus(t, rowreads.WithRepo(repo), old.Msg.Worktree.Id, reliantv1.WorktreeStatus_WORKTREE_STATUS_ACTIVE)
	require.NoError(t, rowreads.Of(repo).ArchiveWorktree(ctx, old.Msg.Worktree.Id))
	taker, err := createNamed(ctx, svc, projectID, "feat", "feat-2", false)
	require.NoError(t, err)
	awaitWorktreeStatus(t, rowreads.WithRepo(repo), taker.Msg.Worktree.Id, reliantv1.WorktreeStatus_WORKTREE_STATUS_ACTIVE)

	_, err = svc.UnarchiveWorktree(ctx, connect.NewRequest(&reliantv1.UnarchiveWorktreeRequest{WorktreeId: old.Msg.Worktree.Id}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	assert.Contains(t, err.Error(), "another worktree in this project now uses that name")
	assert.Contains(t, err.Error(), "archive or rename")

	got, err := store.GetWorktree(ctx, repo.ORM(), old.Msg.Worktree.Id)
	require.NoError(t, err)
	assert.NotNil(t, got.DeletedAt, "still archived")

	// The store guard backs the pre-check: a raw unarchive reports the typed error.
	require.Error(t, rowreads.Of(repo).UnarchiveWorktree(ctx, old.Msg.Worktree.Id))
}
