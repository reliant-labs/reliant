package worktree_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	worktree "github.com/reliant-labs/reliant/internal/handlers/worktree"
)

// Renaming, archiving, unarchiving and removing a workspace each tell the
// owner's other clients, once and only after the row was written, and never as
// a change of files only.
func TestWorkspaceRowWritesAreAnnounced(t *testing.T) {
	t.Parallel()
	renamed := "renamed"
	for name, tc := range map[string]struct {
		archived bool
		call     func(context.Context, *worktree.Service) error
		// removed: the row is gone, so the event may name only the project.
		removed bool
	}{
		"rename": {call: func(ctx context.Context, s *worktree.Service) error {
			_, err := s.UpdateWorktree(ctx, connect.NewRequest(&reliantv1.UpdateWorktreeRequest{WorktreeId: ownWorktreeID, Name: &renamed}))
			return err
		}},
		"archive": {call: func(ctx context.Context, s *worktree.Service) error {
			_, err := s.ArchiveWorktree(ctx, connect.NewRequest(&reliantv1.ArchiveWorktreeRequest{WorktreeId: ownWorktreeID}))
			return err
		}},
		"delete a live one": {call: func(ctx context.Context, s *worktree.Service) error {
			_, err := s.DeleteWorktree(ctx, connect.NewRequest(&reliantv1.DeleteWorktreeRequest{WorktreeId: ownWorktreeID}))
			return err
		}},
		"unarchive": {archived: true, call: func(ctx context.Context, s *worktree.Service) error {
			_, err := s.UnarchiveWorktree(ctx, connect.NewRequest(&reliantv1.UnarchiveWorktreeRequest{WorktreeId: ownWorktreeID}))
			return err
		}},
		"delete an archived one": {archived: true, removed: true, call: func(ctx context.Context, s *worktree.Service) error {
			_, err := s.DeleteWorktree(ctx, connect.NewRequest(&reliantv1.DeleteWorktreeRequest{WorktreeId: ownWorktreeID}))
			return err
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var written bool
			write := func(context.Context, string) error { written = true; return nil }
			repo := ownedWorktreeRepo(t)
			if tc.archived {
				get := repo.GetWorktreeFunc
				repo.GetWorktreeFunc = func(ctx context.Context, id string) (*core.Worktree, error) {
					w, err := get(ctx, id)
					if w != nil {
						at := time.Now()
						w.DeletedAt = &at
					}
					return w, err
				}
			}
			repo.GetLiveBoundThreadRunForWorktreeFunc = func(context.Context, string) (*core.BoundThreadRun, error) { return nil, nil }
			repo.GetLiveWorktreeByNameFunc = func(context.Context, string, string) (*core.Worktree, error) { return nil, nil }
			repo.UpdateWorktreeFunc = func(context.Context, *core.Worktree) error { written = true; return nil }
			repo.ArchiveWorktreeFunc = write
			repo.UnarchiveWorktreeFunc = write
			var forgot bool
			repo.MergeWorktreeCleanupMetadataFunc = func(_ context.Context, id string, fn func(*core.CleanupMetadata, bool) bool) error {
				m := core.CleanupMetadata{LiveAbsent: map[string]core.AbsentAnswer{"d-1": {}}}
				forgot = id == ownWorktreeID && fn(&m, false) && len(m.LiveAbsent) == 0
				return nil
			}

			refetch := &worktree.MockUserRefetch{EmitUserRefetchFunc: func(context.Context, string, core.RefetchType, core.RefetchOpts) error {
				assert.True(t, written, "announced before the row was written")
				return nil
			}}
			deps := subAgentGuardDeps(repo)
			deps.Refetch = refetch
			deps.Rows = &worktree.MockRows{RemoveWorktreeFunc: write}
			deps.Chats = &worktree.MockChats{ListChatsFunc: func(context.Context, core.ChatFilters) ([]*core.Chat, error) { return nil, nil }}
			svc := worktree.NewTestWorktree(t, worktree.WithWorktreeDeps(worktree.WithReadRoles(deps)))

			require.NoError(t, tc.call(worktree.AuthedContext(t), svc))

			assert.Equal(t, name == "unarchive", forgot, "an unarchive also forgets which machines lacked the folder")
			calls := refetch.EmitUserRefetchCalls()
			require.Len(t, calls, 1)
			assert.Equal(t, "test-user", calls[0].UserID)
			assert.Equal(t, core.RefetchWorktreeChanges, calls[0].RefetchType)
			assert.False(t, calls[0].Opts.FilesOnly)
			require.NotNil(t, calls[0].Opts.ProjectID)
			assert.Equal(t, ownProjectID, *calls[0].Opts.ProjectID)
			if tc.removed {
				assert.Nil(t, calls[0].Opts.WorktreeID, "an update cannot reference a removed row")
				return
			}
			require.NotNil(t, calls[0].Opts.WorktreeID)
			assert.Equal(t, ownWorktreeID, *calls[0].Opts.WorktreeID)
		})
	}
}

// A write that fails announces nothing.
func TestWorkspaceRowWriteThatFailsIsNotAnnounced(t *testing.T) {
	t.Parallel()
	repo := ownedWorktreeRepo(t)
	repo.UpdateWorktreeFunc = func(context.Context, *core.Worktree) error { return assert.AnError }
	refetch := &worktree.MockUserRefetch{}
	deps := subAgentGuardDeps(repo)
	deps.Refetch = refetch
	svc := worktree.NewTestWorktree(t, worktree.WithWorktreeDeps(worktree.WithReadRoles(deps)))

	name := "renamed"
	_, err := svc.UpdateWorktree(worktree.AuthedContext(t), connect.NewRequest(&reliantv1.UpdateWorktreeRequest{WorktreeId: ownWorktreeID, Name: &name}))
	require.Error(t, err)
	assert.Empty(t, refetch.EmitUserRefetchCalls())
}
