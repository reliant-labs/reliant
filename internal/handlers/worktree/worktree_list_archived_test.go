package worktree_test

import (
	"context"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/rowreads"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	worktree "github.com/reliant-labs/reliant/internal/handlers/worktree"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/pkg/config"
)

func listWorktreeDeps(repo worktree.Repository) worktree.Deps {
	return worktree.WithReadRoles(worktree.Deps{
		Locks:  &worktree.MockRunControlLocks{},
		Logger: slog.Default(), Config: &config.Config{}, Repo: repo,
		Refetch: &worktree.MockUserRefetch{}, Chats: nil, Rows: nil,
		Projects: nil, ProjectRows: nil, Repos: nil, Daemons: nil,
		Recoveries: &worktree.MockRecoveries{}, GitCredentials: &worktree.StubGitCredentials{},
	})
}

func TestListWorktrees_NeverAsksForArchivedRows(t *testing.T) {
	t.Parallel()

	repo := ownedWorktreeRepo(t)
	var got db.WorktreeFilters
	repo.ListWorktreesFunc = func(_ context.Context, f db.WorktreeFilters) ([]*db.Worktree, error) {
		got = f
		return []*db.Worktree{{ID: "w", ProjectID: ownProjectID}}, nil
	}
	svc := worktree.NewTestWorktree(t, worktree.WithWorktreeDeps(listWorktreeDeps(repo)))

	_, err := svc.ListWorktrees(worktree.AuthedContext(t), connect.NewRequest(&reliantv1.ListWorktreesRequest{ProjectId: ownProjectID}))
	require.NoError(t, err)
	assert.False(t, got.IncludeArchived)
	assert.False(t, got.ArchivedOnly)
	assert.False(t, got.MainOnly)
}

func TestListWorktrees_EmptyFilteredPagesDoNotRepair(t *testing.T) {
	t.Parallel()

	repo := ownedWorktreeRepo(t)
	repo.ListWorktreesFunc = func(context.Context, db.WorktreeFilters) ([]*db.Worktree, error) { return nil, nil }
	repo.CreateWorktreeFunc = func(context.Context, *db.Worktree) error {
		t.Error("ListWorktrees created a worktree for a filtered page")
		return nil
	}
	svc := worktree.NewTestWorktree(t, worktree.WithWorktreeDeps(listWorktreeDeps(repo)))

	chatID := "chat-without-worktrees"
	for _, req := range []*reliantv1.ListWorktreesRequest{
		{ProjectId: ownProjectID, ChatId: &chatID},
		{ProjectId: ownProjectID, MainOnly: true},
	} {
		resp, err := svc.ListWorktrees(worktree.AuthedContext(t), connect.NewRequest(req))
		require.NoError(t, err)
		assert.Empty(t, resp.Msg.Worktrees)
		assert.Zero(t, resp.Msg.Total)
	}
}

func TestListWorktrees_RetainsCompatibilityRepair(t *testing.T) {
	t.Parallel()

	repo := ownedWorktreeRepo(t)
	var rows []*db.Worktree
	var lists int
	repo.ListWorktreesFunc = func(_ context.Context, f db.WorktreeFilters) ([]*db.Worktree, error) {
		lists++
		require.Equal(t, ownProjectID, *f.ProjectID)
		if lists == 2 {
			require.True(t, f.IncludeArchived, "check project-level absence, including archived rows")
			require.Equal(t, 1, f.Limit)
		} else {
			require.False(t, f.IncludeArchived)
			require.Equal(t, 3, f.Limit, "re-list with the original page size plus lookahead")
		}
		return rows, nil
	}
	repo.CreateWorktreeFunc = func(_ context.Context, w *db.Worktree) error {
		require.True(t, w.IsMain)
		require.Equal(t, "/work", w.Path)
		require.Equal(t, "main", w.Branch)
		rows = []*db.Worktree{w}
		return nil
	}
	svc := worktree.NewTestWorktree(t, worktree.WithWorktreeDeps(listWorktreeDeps(repo)))
	resp, err := svc.ListWorktrees(worktree.AuthedContext(t), connect.NewRequest(&reliantv1.ListWorktreesRequest{ProjectId: ownProjectID, Limit: 2}))
	require.NoError(t, err)
	require.Len(t, resp.Msg.Worktrees, 1)
	assert.True(t, resp.Msg.Worktrees[0].IsMain)
	assert.Equal(t, 3, lists)
}

func TestListWorktrees_ArchivedRowsPreventRepair(t *testing.T) {
	t.Parallel()
	repo := ownedWorktreeRepo(t)
	repo.ListWorktreesFunc = func(_ context.Context, f db.WorktreeFilters) ([]*db.Worktree, error) {
		if f.IncludeArchived {
			return []*db.Worktree{{ID: "archived", ProjectID: ownProjectID}}, nil
		}
		return nil, nil
	}
	repo.CreateWorktreeFunc = func(context.Context, *db.Worktree) error {
		t.Fatal("project already has a worktree")
		return nil
	}
	svc := worktree.NewTestWorktree(t, worktree.WithWorktreeDeps(listWorktreeDeps(repo)))
	resp, err := svc.ListWorktrees(worktree.AuthedContext(t), connect.NewRequest(&reliantv1.ListWorktreesRequest{ProjectId: ownProjectID}))
	require.NoError(t, err)
	assert.Empty(t, resp.Msg.Worktrees)
}

// legacyListRepository keeps the daemon read on the store, including when
// the repository facade no longer exposes it.
type legacyListRepository struct {
	rowreads.Repo
}

func (r legacyListRepository) GetDaemon(ctx context.Context, id string) (*db.Daemon, error) {
	return store.NewDaemonExtStore(r.ORM()).GetDaemon(ctx, id)
}

func (r legacyListRepository) GetWorktree(ctx context.Context, id string) (*db.Worktree, error) {
	return store.NewWorktreeExtStore(r.ORM()).GetWorktree(ctx, id)
}

func (r legacyListRepository) ListReposByProject(ctx context.Context, id string) ([]*core.Repo, error) {
	return store.NewRepoExtStore(r.ORM()).ListReposByProject(ctx, id)
}

// Insert after the harness has applied migrations, as an old writer would.
func TestListWorktrees_RepairsLegacyProjectAfterMigrations(t *testing.T) {
	t.Parallel()
	repo := db.NewTestRepo(t)
	userID, projectID := uuid.NewString(), uuid.NewString()
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, userID)
	now := time.Now().UTC()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID: projectID, UserID: userID, Name: "legacy", Path: "/work/legacy",
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	svc := worktree.NewTestWorktree(t, worktree.WithWorktreeDeps(listWorktreeDeps(legacyListRepository{Repo: rowreads.WithRepo(repo)})))
	resp, err := svc.ListWorktrees(ctx, connect.NewRequest(&reliantv1.ListWorktreesRequest{ProjectId: projectID}))
	require.NoError(t, err)
	require.Len(t, resp.Msg.Worktrees, 1)
	assert.True(t, resp.Msg.Worktrees[0].IsMain)
	assert.Equal(t, projectID, resp.Msg.Worktrees[0].ProjectId)
}

func TestListWorktrees_RetriesTransientInitializationFailure(t *testing.T) {
	t.Parallel()
	repo := ownedWorktreeRepo(t)
	var rows []*db.Worktree
	attempts := 0
	repo.ListWorktreesFunc = func(context.Context, db.WorktreeFilters) ([]*db.Worktree, error) { return rows, nil }
	repo.CreateWorktreeFunc = func(_ context.Context, w *db.Worktree) error {
		attempts++
		if attempts == 1 {
			return fmt.Errorf("temporary insert failure")
		}
		rows = []*db.Worktree{w}
		return nil
	}
	// The creation-time initialization failed but left a project behind.
	require.Error(t, repo.CreateWorktree(context.Background(), &db.Worktree{}))
	svc := worktree.NewTestWorktree(t, worktree.WithWorktreeDeps(listWorktreeDeps(repo)))
	resp, err := svc.ListWorktrees(worktree.AuthedContext(t), connect.NewRequest(&reliantv1.ListWorktreesRequest{ProjectId: ownProjectID}))
	require.NoError(t, err)
	require.Len(t, resp.Msg.Worktrees, 1)
	assert.True(t, resp.Msg.Worktrees[0].IsMain)
	assert.Equal(t, 2, attempts)
}

func TestListWorktrees_MainOnlyAsksForMain(t *testing.T) {
	t.Parallel()

	repo := ownedWorktreeRepo(t)
	var got db.WorktreeFilters
	repo.ListWorktreesFunc = func(_ context.Context, f db.WorktreeFilters) ([]*db.Worktree, error) {
		got = f
		return []*db.Worktree{{ID: mainWorktreeID, ProjectID: ownProjectID, IsMain: true}}, nil
	}
	svc := worktree.NewTestWorktree(t, worktree.WithWorktreeDeps(listWorktreeDeps(repo)))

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
	svc := worktree.NewTestWorktree(t, worktree.WithWorktreeDeps(listWorktreeDeps(repo)))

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
