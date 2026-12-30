// Copyright (c) 2026 Reliant Labs

package handlers

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/worker"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/chatviews"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// unchecked is what a thread is told when its workspace's project, or the
// owner's access to it, could not be read.
const unchecked = "could not check the project of this agent's workspace"

// A thread bound to a worktree of an attached project works there only while
// the chat's owner may work in that project.
func TestThreadHome_NeedsAProjectTheChatsOwnerMayWorkIn(t *testing.T) {
	t.Parallel()
	const refused = "the chat's owner has no confirmed access to the project"
	for _, tc := range []struct {
		name    string
		owner   string // the project's owner once the thread is bound, "" for the chat's
		org     string
		members mediaMembers
		reason  error // nil: the thread works there
		says    string
	}{
		{name: "the owner's project"},
		{name: "the owner's org project", org: "org-1", members: mediaMembers{member: true}},
		{name: "another person's project", owner: uuid.NewString(), reason: authz.ErrDenied, says: refused},
		{name: "an org the owner left", org: "org-1", reason: authz.ErrNotOrgMember, says: refused},
		{name: "membership cannot be read", org: "org-1", members: mediaMembers{err: errors.New("down")}, reason: authz.ErrMembershipUnavailable, says: unchecked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, machine := branchGroupChat(t)
			ctx := context.Background()
			apiDir := t.TempDir()
			f.worktreeOf(t, f.api.ID, "only-api", "feat/o", apiDir)
			out := f.spawnIn(t, "only-api", "")
			require.Empty(t, out.Refusal)
			if tc.owner != "" {
				_, err := f.h.DB().ExecContext(ctx, `UPDATE projects SET user_id = $1 WHERE id = $2`, tc.owner, f.api.ID)
				require.NoError(t, err)
			}
			if tc.org != "" {
				_, err := f.h.DB().ExecContext(ctx, `UPDATE projects SET org_id = $1 WHERE id = $2`, tc.org, f.api.ID)
				require.NoError(t, err)
			}
			f.h.env.SetWorkerOptions(worker.Options{BackgroundActivityContext: authz.WithMembership(ctx, tc.members)})

			executor := &daemonLikeExecutor{}
			results := f.runAs(t, machine, executor, out.ThreadID, toolCall(tools.ShellToolName, `{"command":"ls","project":"api"}`))
			if tc.reason == nil {
				require.False(t, results[0].IsError, results[0].Content)
				require.Len(t, executor.requests, 1)
				assert.Equal(t, apiDir, executor.requests[0].WorktreePath)
			} else {
				assert.True(t, results[0].IsError)
				assert.Contains(t, results[0].Content, tc.says)
				assert.Contains(t, results[0].Content, tc.reason.Error())
				assert.Empty(t, executor.requests, "nothing ran")
				assert.Empty(t, executor.ensures, "nor was the workspace checked or repaired")

				// A tool that needs no machine still runs, bound to no
				// workspace.
				results = f.runAs(t, machine, executor, out.ThreadID, toolCall(tools.ToolReportBug, `{}`))
				require.False(t, results[0].IsError, results[0].Content)
				require.Len(t, executor.requests, 1)
				assert.Equal(t, f.project, executor.requests[0].ProjectID)
				assert.Empty(t, executor.requests[0].WorktreeID)
			}

			f.h.CreateTestUserMessage(ctx, f.chat, out.ThreadID)
			driver, err := tryChatProjectsThreadTurn(t, f.h, f.chat, out.ThreadID, true, machine)
			if tc.reason == nil {
				require.NoError(t, err)
				require.NotEmpty(t, driver.prompts)
				assert.Contains(t, driver.prompts[0], "Your working directory is: "+apiDir)
				return
			}
			require.ErrorContains(t, err, tc.says)
			assert.Empty(t, driver.prompts, "no model call")
			// An outage is not an answer about the project: the turn retries.
			// (The worker takes the retry verdict from anywhere in the chain,
			// flattenForTemporal; the message shows the chain.)
			if tc.reason == authz.ErrMembershipUnavailable {
				assert.NotContains(t, err.Error(), "retryable: false")
			} else {
				assert.Contains(t, err.Error(), "type: TerminalError, retryable: false")
			}
		})
	}
}

// A worktree or project that is gone is no home, and no refusal.
func TestThreadHome_AGoneWorktreeOrProjectIsNoHome(t *testing.T) {
	t.Parallel()
	f, _ := branchGroupChat(t)
	ctx := context.Background()
	rows := workspaceRowsOf(f.h.Repo())
	chat, err := chatviews.Of(rowreads.WithRepo(f.h.Repo())).GetChat(ctx, f.chat)
	require.NoError(t, err)
	primary, err := rows.GetProject(ctx, f.project)
	require.NoError(t, err)

	home, err := threadHome(ctx, rows, chat, primary, uuid.NewString())
	require.NoError(t, err)
	assert.Nil(t, home, "a gone worktree")

	wt := f.worktreeOf(t, f.api.ID, "only-api", "feat/o", t.TempDir())
	home, err = threadHome(ctx, goneProjects{rows}, chat, primary, wt.ID)
	require.NoError(t, err)
	assert.Nil(t, home, "a gone project")
}

// goneProjects reads worktrees as rows does, and finds no project.
type goneProjects struct{ projectReader }

func (goneProjects) GetProject(context.Context, string) (*db.Project, error) {
	return nil, svcerr.NotFound("project")
}

// readFault is a database that stops answering one of a thread home's two
// reads: the worktree's, after the caller's own read of it, or its project's.
type readFault struct {
	worktree      string // the worktree whose second and later reads fail
	project       string // the project whose reads fail
	worktreeReads int
}

var errReadFault = errors.New("the database is away")

func (f *readFault) onWorktree(id string) error {
	if id != f.worktree {
		return nil
	}
	f.worktreeReads++
	if f.worktreeReads > 1 {
		return errReadFault
	}
	return nil
}

func (f *readFault) onProject(id string) error {
	if id == f.project {
		return errReadFault
	}
	return nil
}

type faultyRows struct {
	WorkspaceRows
	fault *readFault
}

func (r faultyRows) GetWorktree(ctx context.Context, id string) (*db.Worktree, error) {
	if err := r.fault.onWorktree(id); err != nil {
		return nil, err
	}
	return r.WorkspaceRows.GetWorktree(ctx, id)
}

func (r faultyRows) GetProject(ctx context.Context, id string) (*db.Project, error) {
	if err := r.fault.onProject(id); err != nil {
		return nil, err
	}
	return r.WorkspaceRows.GetProject(ctx, id)
}

type faultyStore struct {
	CallLLMStore
	fault *readFault
}

func (s faultyStore) GetWorktree(ctx context.Context, id string) (*db.Worktree, error) {
	if err := s.fault.onWorktree(id); err != nil {
		return nil, err
	}
	return s.CallLLMStore.GetWorktree(ctx, id)
}

func (s faultyStore) GetProject(ctx context.Context, id string) (*db.Project, error) {
	if err := s.fault.onProject(id); err != nil {
		return nil, err
	}
	return s.CallLLMStore.GetProject(ctx, id)
}

// A read that fails skips no check: the thread does not work as the primary's
// in a workspace of another project.
func TestThreadHome_AReadThatFailsIsNotNoHome(t *testing.T) {
	t.Parallel()
	for _, read := range []string{"worktree", "project"} {
		t.Run(read, func(t *testing.T) {
			t.Parallel()
			f, _ := branchGroupChat(t)
			ctx := context.Background()
			wt := f.worktreeOf(t, f.api.ID, "only-api", "feat/o", t.TempDir())
			out := f.spawnIn(t, "only-api", "")
			require.Empty(t, out.Refusal)
			fault := func() *readFault {
				if read == "worktree" {
					return &readFault{worktree: wt.ID}
				}
				return &readFault{project: f.api.ID}
			}
			executor := &daemonLikeExecutor{}
			activity := func() *ExecuteToolsActivity {
				return NewExecuteToolsActivity(rowreads.WithRepo(f.h.Repo()), faultyRows{workspaceRowsOf(f.h.Repo()), fault()}, toolCallsOf(f.h.Repo()), executor).
					WithChatProjects(store.NewChatProjectExtStore(f.h.Repo().ORM()))
			}

			t.Run("a machine tool call", func(t *testing.T) {
				tec, refusal := activity().loadToolExecutionContext(ctx, f.chat, out.ThreadID, tools.ShellToolName, `{"command":"ls"}`, "call-1", f.primaryDir)
				assert.Nil(t, tec)
				assert.Contains(t, refusal, unchecked)
				assert.Contains(t, refusal, "temporary")
			})

			t.Run("a tool call that needs no machine", func(t *testing.T) {
				tec, refusal := activity().loadToolExecutionContext(ctx, f.chat, out.ThreadID, tools.ToolReportBug, `{}`, "call-2", f.primaryDir)
				require.Empty(t, refusal)
				assert.Equal(t, f.project, tec.project.ID)
				assert.Empty(t, tec.worktree.ID, "bound to no workspace")
				assert.False(t, tec.worktreeThreadBound)
			})

			t.Run("the batch's workspace check", func(t *testing.T) {
				batch := activity().ensureBatchWorkspace(ctx, &RuntimeContext{ChatID: f.chat, Thread: out.ThreadID},
					[]message.ToolCall{toolCall(tools.ShellToolName, `{"command":"ls"}`)}, func(message.ToolCall) bool { return false }, "")
				assert.Contains(t, batch.blocked, unchecked)
				assert.Empty(t, executor.ensures, "the workspace is neither checked nor repaired")
			})

			t.Run("a model turn", func(t *testing.T) {
				f.h.CreateTestUserMessage(ctx, f.chat, out.ThreadID)
				driver, err := chatProjectsThreadTurnOver(t, f.h, faultyStore{catalogpintest.Repo(t, f.h.Repo()), fault()}, f.chat, out.ThreadID, true)
				require.ErrorContains(t, err, unchecked)
				assert.NotContains(t, err.Error(), "retryable: false")
				assert.Empty(t, driver.prompts, "no model call")
			})
		})
	}
}

// A spawn binds a thread only to a worktree of one of the chat's projects, by
// id or by name.
func TestSpawnWorktree_NeverOfAProjectTheChatIsNotIn(t *testing.T) {
	t.Parallel()
	f, _ := branchGroupChat(t)
	other := &db.Project{ID: uuid.NewString(), UserID: uuid.NewString(), Name: "theirs", Path: "/creator/theirs"}
	require.NoError(t, rowreads.Of(f.h.Repo()).CreateProject(context.Background(), other))
	wt := f.worktreeOf(t, other.ID, "their-branch", "feat/t", t.TempDir())

	for _, worktree := range []string{wt.ID, "their-branch"} {
		out := f.spawnIn(t, worktree, "")
		assert.Contains(t, out.Refusal, "none of this chat's projects has an active worktree of that name or id", worktree)
		assert.Empty(t, out.ThreadID, worktree)
	}
}
