package worktree_test

import (
	"context"
	"fmt"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	worktree "github.com/reliant-labs/reliant/internal/handlers/worktree"
)

func TestListWorktrees_NeverAsksForArchivedRows(t *testing.T) {
	t.Parallel()

	repo := ownedWorktreeRepo(t)
	var got db.WorktreeFilters
	repo.ListWorktreesFunc = func(_ context.Context, f db.WorktreeFilters) ([]*db.Worktree, error) {
		got = f
		return []*db.Worktree{{ID: "w", ProjectID: ownProjectID}}, nil
	}
	svc := worktree.NewTestWorktree(t, worktree.WithWorktreeDeps(worktree.WithReadRoles(worktree.Deps{Repo: repo})))

	_, err := svc.ListWorktrees(worktree.AuthedContext(t), connect.NewRequest(&reliantv1.ListWorktreesRequest{ProjectId: ownProjectID}))
	require.NoError(t, err)
	assert.False(t, got.IncludeArchived)
	assert.False(t, got.ArchivedOnly)
	assert.False(t, got.MainOnly)
}

// ListWorktrees is a read (NO_SIDE_EFFECTS): a project with no worktree
// lists none, and nothing is created. The main worktree is created with the
// project (store.EnsureMainWorktree).
func TestListWorktrees_EmptyProjectCreatesNothing(t *testing.T) {
	t.Parallel()

	repo := ownedWorktreeRepo(t)
	repo.ListWorktreesFunc = func(context.Context, db.WorktreeFilters) ([]*db.Worktree, error) { return nil, nil }
	repo.CreateWorktreeFunc = func(context.Context, *db.Worktree) error {
		t.Error("ListWorktrees created a worktree")
		return nil
	}
	svc := worktree.NewTestWorktree(t, worktree.WithWorktreeDeps(worktree.WithReadRoles(worktree.Deps{Repo: repo})))

	for _, req := range []*reliantv1.ListWorktreesRequest{{ProjectId: ownProjectID}, {ProjectId: ownProjectID, MainOnly: true}} {
		resp, err := svc.ListWorktrees(worktree.AuthedContext(t), connect.NewRequest(req))
		require.NoError(t, err)
		assert.Empty(t, resp.Msg.Worktrees)
		assert.Zero(t, resp.Msg.Total)
	}
}

func TestListWorktrees_MainOnlyAsksForMain(t *testing.T) {
	t.Parallel()

	repo := ownedWorktreeRepo(t)
	var got db.WorktreeFilters
	repo.ListWorktreesFunc = func(_ context.Context, f db.WorktreeFilters) ([]*db.Worktree, error) {
		got = f
		return []*db.Worktree{{ID: mainWorktreeID, ProjectID: ownProjectID, IsMain: true}}, nil
	}
	svc := worktree.NewTestWorktree(t, worktree.WithWorktreeDeps(worktree.WithReadRoles(worktree.Deps{Repo: repo})))

	resp, err := svc.ListWorktrees(worktree.AuthedContext(t), connect.NewRequest(&reliantv1.ListWorktreesRequest{ProjectId: ownProjectID, MainOnly: true}))
	require.NoError(t, err)
	assert.True(t, got.MainOnly)
	require.Len(t, resp.Msg.Worktrees, 1)
	assert.True(t, resp.Msg.Worktrees[0].IsMain)
}

func TestListArchivedWorktrees_PagesAndAsksOnlyForArchived(t *testing.T) {
	t.Parallel()

	repo := ownedWorktreeRepo(t)
	all := make([]*db.Worktree, 130)
	for i := range all {
		all[i] = &db.Worktree{ID: fmt.Sprintf("a-%03d", i), ProjectID: ownProjectID}
	}
	repo.ListWorktreesFunc = func(_ context.Context, f db.WorktreeFilters) ([]*db.Worktree, error) {
		require.True(t, f.ArchivedOnly, "the archived RPC reads archived rows only")
		if f.Offset >= len(all) {
			return nil, nil
		}
		return all[f.Offset:min(f.Offset+f.Limit, len(all))], nil
	}
	svc := worktree.NewTestWorktree(t, worktree.WithWorktreeDeps(worktree.WithReadRoles(worktree.Deps{Repo: repo})))

	var ids []string
	token := ""
	pages := 0
	for {
		req := &reliantv1.ListArchivedWorktreesRequest{ProjectId: ownProjectID}
		if token != "" {
			req.PageToken = &token
		}
		resp, err := svc.ListArchivedWorktrees(worktree.AuthedContext(t), connect.NewRequest(req))
		require.NoError(t, err)
		pages++
		for _, w := range resp.Msg.Worktrees {
			ids = append(ids, w.Id)
		}
		if token = resp.Msg.NextPageToken; token == "" {
			break
		}
		require.Less(t, pages, 10)
	}
	assert.Equal(t, 2, pages)
	assert.Len(t, ids, 130)
}

func TestListArchivedWorktrees_RejectsForeignProjectAndBadToken(t *testing.T) {
	t.Parallel()

	svc := newOwnedWorktreeService(t)

	_, err := svc.ListArchivedWorktrees(worktree.AuthedContext(t), connect.NewRequest(&reliantv1.ListArchivedWorktreesRequest{ProjectId: "p-2"}))
	require.Error(t, err)
	assert.NotEqual(t, connect.Code(0), svcerr.Code(err))

	bad := "not-a-token!"
	_, err = svc.ListArchivedWorktrees(worktree.AuthedContext(t), connect.NewRequest(&reliantv1.ListArchivedWorktreesRequest{ProjectId: ownProjectID, PageToken: &bad}))
	assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))

	_, err = svc.ListArchivedWorktrees(worktree.AuthedContext(t), connect.NewRequest(&reliantv1.ListArchivedWorktreesRequest{}))
	assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
}
