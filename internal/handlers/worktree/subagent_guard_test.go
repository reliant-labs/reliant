// Copyright (c) 2025 Reliant Labs
package worktree_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/errreason"
	worktree "github.com/reliant-labs/reliant/internal/handlers/worktree"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/pkg/config"
)

// The UI's Archive (ArchiveWorktree, and DeleteWorktree of a live workspace)
// refuses while a sub-agent spawned into the workspace has a live run, as the
// worktree tool's delete and the sweep's auto-archive do (reliant#3939): it
// archives nothing, cancels no chat, and says which sub-agent and where to
// stop it.
func TestArchive_RefusesWhileASubAgentRunIsLive(t *testing.T) {
	t.Parallel()
	for _, status := range []core.WorkflowStatus{{State: core.WorkflowStatePending}, core.Active(), core.Paused()} {
		for _, rpc := range []string{"ArchiveWorktree", "DeleteWorktree"} {
			t.Run(rpc+"/"+status.Label(), func(t *testing.T) {
				t.Parallel()
				repo := ownedWorktreeRepo(t)
				var asked []string
				repo.GetLiveBoundThreadRunForWorktreeFunc = func(_ context.Context, id string) (*core.BoundThreadRun, error) {
					asked = append(asked, id)
					return &core.BoundThreadRun{
						ThreadID: "thread-1", ThreadTitle: "researcher", ChatID: "chat-parent", ChatTitle: "Fix login",
						WorkflowID: "run-1", Status: status,
					}, nil
				}
				repo.ArchiveWorktreeFunc = func(context.Context, string) error {
					t.Fatal("the worktree was archived under a live sub-agent")
					return nil
				}
				repo.ListChatsFunc = func(context.Context, core.ChatFilters) ([]*core.Chat, error) {
					t.Fatal("the workspace's chats were archived under a live sub-agent")
					return nil, nil
				}
				svc := worktree.NewTestWorktree(t, worktree.WithWorktreeDeps(worktree.WithReadRoles(worktree.Deps{
					Repo: repo, Logger: slog.Default(), Config: &config.Config{},
					Refetch: &worktree.MockUserRefetch{}, Chats: &worktree.MockChats{},
					Rows:     &worktree.MockRows{GetWorktreeFunc: repo.GetWorktree},
					Projects: projectaccesstest.For(repo), ProjectRows: &worktree.MockProjectReader{},
					Repos: &worktree.MockRepoLister{}, Daemons: &worktree.MockDaemonReader{},
					Recoveries: &worktree.MockRecoveries{}, GitCredentials: &worktree.StubGitCredentials{},
				})))

				err := archive(t, svc, rpc, ownWorktreeID)

				require.Error(t, err)
				assert.Equal(t, []string{ownWorktreeID}, asked)
				assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
				reason, _ := svcerr.ReasonOf(err)
				assert.Equal(t, errreason.WorktreeSubAgentRunning, reason)
				assert.Equal(t, "chat-parent", svcerr.MetaOf(err).Get(errreason.SubAgentChatHeader))
				msg := svcerr.ToConnect(err).Message()
				for _, want := range []string{`"researcher"`, status.Label(), "thread-1", `"Fix login"`, "Stop it"} {
					assert.Contains(t, msg, want)
				}
			})
		}
	}
}

// No live sub-agent (none bound, or every one finished): the archive goes on.
func TestArchive_ProceedsWithNoLiveSubAgent(t *testing.T) {
	t.Parallel()
	for _, rpc := range []string{"ArchiveWorktree", "DeleteWorktree"} {
		t.Run(rpc, func(t *testing.T) {
			t.Parallel()
			repo := ownedWorktreeRepo(t)
			repo.GetLiveBoundThreadRunForWorktreeFunc = func(context.Context, string) (*core.BoundThreadRun, error) { return nil, nil }
			archived := ""
			repo.ArchiveWorktreeFunc = func(_ context.Context, id string) error { archived = id; return nil }
			repo.ListChatsFunc = func(context.Context, core.ChatFilters) ([]*core.Chat, error) { return nil, nil }
			svc := worktree.NewTestWorktree(t, worktree.WithWorktreeDeps(worktree.WithReadRoles(worktree.Deps{
				Repo: repo, Logger: slog.Default(), Config: &config.Config{},
				Refetch: &worktree.MockUserRefetch{}, Chats: &worktree.MockChats{},
				Rows:     &worktree.MockRows{GetWorktreeFunc: repo.GetWorktree},
				Projects: projectaccesstest.For(repo), ProjectRows: &worktree.MockProjectReader{},
				Repos: &worktree.MockRepoLister{}, Daemons: &worktree.MockDaemonReader{},
				Recoveries: &worktree.MockRecoveries{}, GitCredentials: &worktree.StubGitCredentials{},
			})))

			require.NoError(t, archive(t, svc, rpc, ownWorktreeID))
			assert.Equal(t, ownWorktreeID, archived)
		})
	}
}

// A lookup that fails refuses the archive rather than archiving blind.
func TestArchive_FailsClosedWhenTheSubAgentLookupFails(t *testing.T) {
	t.Parallel()
	repo := ownedWorktreeRepo(t)
	repo.GetLiveBoundThreadRunForWorktreeFunc = func(context.Context, string) (*core.BoundThreadRun, error) {
		return nil, errors.New("db down")
	}
	repo.ArchiveWorktreeFunc = func(context.Context, string) error {
		t.Fatal("archived after the sub-agent lookup failed")
		return nil
	}
	svc := worktree.NewTestWorktree(t, worktree.WithWorktreeDeps(worktree.WithReadRoles(worktree.Deps{
		Repo: repo, Logger: slog.Default(), Config: &config.Config{},
		Refetch: &worktree.MockUserRefetch{}, Chats: &worktree.MockChats{},
		Rows:     &worktree.MockRows{GetWorktreeFunc: repo.GetWorktree},
		Projects: projectaccesstest.For(repo), ProjectRows: &worktree.MockProjectReader{},
		Repos: &worktree.MockRepoLister{}, Daemons: &worktree.MockDaemonReader{},
		Recoveries: &worktree.MockRecoveries{}, GitCredentials: &worktree.StubGitCredentials{},
	})))

	err := archive(t, svc, "ArchiveWorktree", ownWorktreeID)
	require.Error(t, err)
	assert.Equal(t, connect.CodeInternal, svcerr.Code(err))
}

func archive(t *testing.T, svc *worktree.Service, rpc, id string) error {
	t.Helper()
	ctx := worktree.AuthedContext(t)
	if rpc == "DeleteWorktree" {
		_, err := svc.DeleteWorktree(ctx, connect.NewRequest(&reliantv1.DeleteWorktreeRequest{WorktreeId: id}))
		return err
	}
	_, err := svc.ArchiveWorktree(ctx, connect.NewRequest(&reliantv1.ArchiveWorktreeRequest{WorktreeId: id}))
	return err
}
