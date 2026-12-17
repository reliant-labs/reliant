// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/projectcheckout"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// runAs runs one batch of calls in the chat, as thread, on machine, with
// executor standing in for the daemon, and returns the results in order.
func (f *multiProjectChat) runAs(t *testing.T, machine *branchMachine, executor *daemonLikeExecutor, thread string, calls ...message.ToolCall) []*message.ToolResult {
	t.Helper()
	act := NewExecuteToolsActivity(rowreads.WithRepo(f.h.Repo()), workspaceRowsOf(f.h.Repo()), toolCallsOf(f.h.Repo()), executor).
		WithChatProjects(store.NewChatProjectExtStore(f.h.Repo().ORM())).
		WithDaemonRouter(machine).
		WithChatBranches(NewChatBranchStore(rowreads.WithRepo(f.h.Repo()), store.NewChatProjectExtStore(f.h.Repo().ORM())))
	var output ExecuteToolsOutput
	require.NoError(t, f.h.ExecuteActivity(act.Execute, ExecuteToolsInput{
		ChatID: f.chat, Thread: thread, ProjectPath: f.primaryDir, ToolCalls: calls,
	}, &output), "a branch workspace never fails the activity")
	require.Len(t, output.ToolResults, len(calls))
	out := make([]*message.ToolResult, len(calls))
	for i, r := range output.ToolResults {
		out[i] = &message.ToolResult{Content: r.GetContent(), IsError: r.GetIsError()}
	}
	return out
}

func toolCall(name, input string) message.ToolCall {
	return message.ToolCall{ID: "toolu_" + uuid.NewString(), Name: name, Input: input}
}

// worktreeOf records an active worktree of project, named name on branch,
// at path.
func (f *multiProjectChat) worktreeOf(t *testing.T, projectID, name, branch, path string) *db.Worktree {
	t.Helper()
	now := time.Now().UTC()
	wt := &db.Worktree{ID: uuid.NewString(), Name: name, Path: path, Branch: branch, BaseBranch: "main", ProjectID: projectID, Status: 1,
		CreatedAt: now, UpdatedAt: now, LastActive: now}
	require.NoError(t, rowreads.Of(f.h.Repo()).CreateWorktree(context.Background(), wt))
	return wt
}

// missingBranch is a daemon whose branch workspace at gone is not on disk:
// recreate says whether worktree.ensure can put it back from its branch.
func missingBranch(gone string, recreate bool) func(req toolexec.WorkspaceEnsureRequest) (*toolexec.WorkspaceEnsureResponse, error) {
	return func(req toolexec.WorkspaceEnsureRequest) (*toolexec.WorkspaceEnsureResponse, error) {
		if !samePath(req.Path, gone) {
			return &toolexec.WorkspaceEnsureResponse{Status: toolexec.WorkspacePresent, Path: req.Path}, nil
		}
		if _, err := os.Stat(gone); err == nil {
			return &toolexec.WorkspaceEnsureResponse{Status: toolexec.WorkspacePresent, Path: req.Path}, nil
		}
		if recreate && req.Repair {
			if err := os.MkdirAll(gone, 0o755); err != nil {
				return nil, err
			}
			return &toolexec.WorkspaceEnsureResponse{Status: toolexec.WorkspaceRepaired, Path: gone, Notice: &toolexec.WorkspaceNotice{
				Kind: toolexec.NoticeRepaired, WorkspacePath: gone, RunningIn: gone, Branch: req.Branch, Checkouts: []string{""},
			}}, nil
		}
		fallback := req.FallbackPath
		if fallback == "" {
			fallback = os.TempDir()
		}
		return &toolexec.WorkspaceEnsureResponse{Status: toolexec.WorkspaceFallback, Path: fallback, Detail: "branch '" + req.Branch + "' no longer exists in the project's repository"}, nil
	}
}

// An attached project's branch workspace whose directory was deleted outside
// Reliant is recreated where it was, from its branch, before the batch's
// calls run: the binding is kept, and the call runs there.
func TestChatBranches_AMissingAttachedBranchIsRecreatedWhereItWas(t *testing.T) {
	t.Parallel()
	f, machine := branchGroupChat(t)
	ctx := context.Background()
	gone := filepath.Join(t.TempDir(), "api-feature")
	wt := f.worktreeOf(t, f.api.ID, "feature", "feat/x", gone)
	_, err := store.BindChatBranch(ctx, f.h.Repo().ORM(), f.chat, f.api.ID, wt.ID, "")
	require.NoError(t, err)

	executor := &daemonLikeExecutor{ensure: missingBranch(gone, true)}
	results := f.runAs(t, machine, executor, f.chat, toolCall(tools.ToolView, `{"file_path":"a.go","project":"api"}`))
	require.False(t, results[0].IsError, results[0].Content)
	require.Len(t, executor.requests, 1)
	assert.Equal(t, gone, executor.requests[0].WorktreePath, "the call ran in the recreated workspace")
	assert.Equal(t, f.api.ID, executor.requests[0].ProjectID)
	assert.Contains(t, results[0].Content, "[Workspace recreated]")

	var repairs []toolexec.WorkspaceEnsureRequest
	for _, req := range executor.ensures {
		if samePath(req.Path, gone) {
			repairs = append(repairs, req)
		}
	}
	require.Len(t, repairs, 1, "checked once a batch")
	assert.True(t, repairs[0].Repair)
	assert.Equal(t, "feat/x", repairs[0].Branch)
	assert.Equal(t, wt.ID, repairs[0].WorktreeID)
	assert.Equal(t, []toolexec.WorkspaceEnsureRepo{{RepoPath: f.apiDir, Rel: ""}}, repairs[0].Repos, "from the project's checkout on the machine")
	assert.Empty(t, repairs[0].FallbackPath, "a branch workspace never falls back to the main checkout")
	assert.Equal(t, wt.ID, f.attachedBinding(t, f.api.ID), "the binding is kept")
}

// One that cannot be recreated (its branch is gone) refuses the project's
// calls with the reason: nothing runs, and its main checkout is not used. The
// worktree tool's create with `project` then replaces the lost binding.
func TestChatBranches_AMissingAttachedBranchThatCannotBeRecreatedIsNeverReplacedByMain(t *testing.T) {
	t.Parallel()
	f, machine := branchGroupChat(t)
	ctx := context.Background()
	gone := filepath.Join(t.TempDir(), "api-feature")
	wt := f.worktreeOf(t, f.api.ID, "feature", "feat/x", gone)
	_, err := store.BindChatBranch(ctx, f.h.Repo().ORM(), f.chat, f.api.ID, wt.ID, "")
	require.NoError(t, err)

	executor := &daemonLikeExecutor{ensure: missingBranch(gone, false)}
	results := f.runAs(t, machine, executor, f.chat, toolCall(tools.ToolWrite, `{"file_path":"b.go","content":"x","project":"api"}`))
	assert.True(t, results[0].IsError)
	assert.Contains(t, results[0].Content, "could not be recreated from its branch: branch 'feat/x' no longer exists")
	assert.Contains(t, results[0].Content, "the project's main checkout was not used")
	assert.Empty(t, executor.requests, "nothing ran")
	_, err = os.Stat(gone)
	assert.True(t, os.IsNotExist(err))

	fresh := f.worktreeOf(t, f.api.ID, "fresh", "feat/y", t.TempDir()) // what the tool would create
	executor = &daemonLikeExecutor{ensure: missingBranch(gone, false)}
	results = f.runAs(t, machine, executor, f.chat, toolCall(tools.ToolWorktree, `{"action":"create","name":"fresh","project":"api"}`))
	require.False(t, results[0].IsError, results[0].Content)
	require.Len(t, executor.requests, 1)
	assert.Equal(t, f.apiDir, executor.requests[0].WorktreePath, "the worktree tool runs in the project's main checkout")
	assert.Contains(t, results[0].Content, `"fresh" is now this chat's branch workspace of "api"`)
	assert.Equal(t, fresh.ID, f.attachedBinding(t, f.api.ID), "the lost binding is replaced")
}

// The primary's branch workspace that cannot be recreated leaves the batch in
// the main checkout, as it always has, with its notice; but an edit naming
// the primary is refused rather than made there.
func TestChatBranches_AnEditIsNotMadeInThePrimarysMainCheckoutWhenItsBranchIsLost(t *testing.T) {
	t.Parallel()
	f, machine := branchGroupChat(t)
	gone := filepath.Join(t.TempDir(), "primary-feature")
	f.h.CreateTestWorktree(context.Background(), f.project, f.chat, gone)

	executor := &daemonLikeExecutor{ensure: missingBranch(gone, false)}
	results := f.runAs(t, machine, executor, f.chat, toolCall(tools.ToolWrite, `{"file_path":"b.go","content":"x","project":"Test Project"}`))
	assert.True(t, results[0].IsError)
	assert.Contains(t, results[0].Content, "the project's main checkout was not used")
	assert.Empty(t, executor.requests, "nothing ran in the main checkout")
}

// userUpdatesOf is every user update of the chat's user about the chat.
func (f *multiProjectChat) chatConfigUpdates(t *testing.T) []map[string]string {
	t.Helper()
	updates, err := f.h.Repo().GetUserUpdatesSince(context.Background(), f.user, 0, 1000)
	require.NoError(t, err)
	var out []map[string]string
	for _, u := range updates {
		if u.UpdateType != reliantv1.UserUpdateType_USER_UPDATE_TYPE_CHAT_CONFIG_CHANGED || u.ChatID == nil || *u.ChatID != f.chat {
			continue
		}
		var data map[string]string
		if json.Unmarshal(u.Data, &data) == nil {
			out = append(out, data)
		}
	}
	return out
}

// When a group chat's primary gets its branch workspace mid-run, the chat's
// clients are told, as for any other change of the chat's workspace: the
// open chat follows it without a reload.
func TestChatBranches_ThePrimarysNewBranchIsAnnounced(t *testing.T) {
	t.Parallel()
	f, machine := branchGroupChat(t)
	ctx := context.Background()
	apiBranch := f.worktreeOf(t, f.api.ID, "feature", "feat/x", t.TempDir())
	_, err := store.BindChatBranch(ctx, f.h.Repo().ORM(), f.chat, f.api.ID, apiBranch.ID, "")
	require.NoError(t, err)
	assert.Empty(t, f.chatConfigUpdates(t), "an attached project's binding is not the chat's workspace")

	results := f.runAs(t, machine, &daemonLikeExecutor{}, f.chat, toolCall(tools.ToolWrite, `{"file_path":"b.go","content":"x","project":"Test Project"}`))
	require.False(t, results[0].IsError, results[0].Content)
	chat, err := store.GetChat(ctx, f.h.Repo().ORM(), f.chat)
	require.NoError(t, err)
	require.NotNil(t, chat.WorktreeID)
	assert.Equal(t, []map[string]string{{"chat_id": f.chat, "worktree_id": *chat.WorktreeID}}, f.chatConfigUpdates(t))
}

// So is one the worktree tool's create binds.
func TestChatBranches_ThePrimarysCreatedBranchIsAnnounced(t *testing.T) {
	t.Parallel()
	f, machine := branchGroupChat(t)
	made := f.worktreeOf(t, f.project, "feature", "feat/x", t.TempDir())

	results := f.runAs(t, machine, &daemonLikeExecutor{}, f.chat, toolCall(tools.ToolWorktree, `{"action":"create","name":"feature","project":"Test Project"}`))
	require.False(t, results[0].IsError, results[0].Content)
	assert.Equal(t, []map[string]string{{"chat_id": f.chat, "worktree_id": made.ID}}, f.chatConfigUpdates(t))
}

// spawnIn runs CreateWorkflowWithThread for a spawn in the chat with
// worktree (and project, spawn's `project`), with the group chat's projects
// wired.
func (f *multiProjectChat) spawnIn(t *testing.T, worktree, project string) CreateWorkflowWithThreadOutput {
	t.Helper()
	repo := rowreads.WithRepo(f.h.Repo())
	// Creating a thread interrupts nothing: no chat access, signal or
	// tool cancellation is needed.
	svc := threads.New(threads.Deps{Repo: repo, Messages: store.NewMessageExtStore(f.h.Repo().ORM()), Senders: store.NewThreadExtStore(f.h.Repo().ORM()),
		Chats: nil, Signaler: nil, ToolCanceler: nil})
	act := NewCreateWorkflowWithThreadActivity(svc, repo, workflowRunsOf(f.h.Repo())).
		WithChatProjects(store.NewChatProjectExtStore(f.h.Repo().ORM()), repo)
	threadID := uuid.NewString()
	origin := db.ThreadOriginSpawn
	env := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
	env.RegisterActivity(act.Execute)
	val, err := env.ExecuteActivity(act.Execute, CreateWorkflowWithThreadInput{
		WorkflowID: uuid.NewString(), WorkflowName: "builtin://agent", ChatID: f.chat, ThreadID: threadID,
		Origin: &origin, Worktree: worktree, WorktreeProject: project,
	})
	require.NoError(t, err)
	var out CreateWorkflowWithThreadOutput
	require.NoError(t, val.Get(&out))
	if out.Refusal == "" {
		out.ThreadID = threadID
	}
	return out
}

func (f *multiProjectChat) threadWorktree(t *testing.T, threadID string) string {
	t.Helper()
	th, err := store.GetThread(context.Background(), f.h.Repo().ORM(), threadID)
	require.NoError(t, err)
	return ptrValue(th.WorktreeID)
}

// A group chat's spawn(worktree: …) finds the worktree in any of its
// projects; a name more than one has is refused with the choices as
// `project/name`, and either qualifier picks one.
func TestSpawnWorktree_AGroupChatResolvesAcrossItsProjects(t *testing.T) {
	t.Parallel()
	f, _ := branchGroupChat(t)
	primaryShared := f.worktreeOf(t, f.project, "shared", "feat/s", t.TempDir())
	apiShared := f.worktreeOf(t, f.api.ID, "shared", "feat/s", t.TempDir())
	apiOnly := f.worktreeOf(t, f.api.ID, "only-api", "feat/o", t.TempDir())

	out := f.spawnIn(t, "only-api", "")
	require.Empty(t, out.Refusal)
	assert.Equal(t, apiOnly.ID, f.threadWorktree(t, out.ThreadID), "an attached project's worktree")

	out = f.spawnIn(t, "shared", "")
	assert.Contains(t, out.Refusal, `more than one of this chat's projects has an active worktree of that name: "Test Project/shared", "api/shared"`)

	out = f.spawnIn(t, "api/shared", "")
	require.Empty(t, out.Refusal)
	assert.Equal(t, apiShared.ID, f.threadWorktree(t, out.ThreadID))

	out = f.spawnIn(t, "shared", "Test Project")
	require.Empty(t, out.Refusal)
	assert.Equal(t, primaryShared.ID, f.threadWorktree(t, out.ThreadID))

	out = f.spawnIn(t, "shared", "nope")
	assert.Contains(t, out.Refusal, `"nope" is not one of this chat's projects ("Test Project", "api")`)

	out = f.spawnIn(t, "missing", "")
	assert.Contains(t, out.Refusal, `none of this chat's projects has an active worktree of that name or id`)
	assert.Contains(t, out.Refusal, `"api/only-api"`)
}

// A chat that is not a group chat looks in its primary alone, as before: an
// attached project's worktree is not found.
func TestSpawnWorktree_AChatThatIsNotAGroupLooksInItsPrimaryAlone(t *testing.T) {
	t.Parallel()
	f := newMultiProjectChat(t)
	f.worktreeOf(t, f.api.ID, "only-api", "feat/o", t.TempDir())
	out := f.spawnIn(t, "only-api", "")
	assert.Contains(t, out.Refusal, "does not exist in this project")
}

// A sub-agent spawned into an attached project's worktree works as that
// project's: a call naming it runs in its own worktree, one naming the
// primary in the primary's checkout, and one naming neither is refused.
func TestChatBranches_ASubAgentInAnAttachedProjectsWorktreeRunsThere(t *testing.T) {
	t.Parallel()
	f, machine := branchGroupChat(t)
	apiDir := t.TempDir()
	apiWT := f.worktreeOf(t, f.api.ID, "only-api", "feat/o", apiDir)
	out := f.spawnIn(t, "only-api", "")
	require.Empty(t, out.Refusal)

	executor := &daemonLikeExecutor{}
	results := f.runAs(t, machine, executor, out.ThreadID,
		toolCall(tools.ShellToolName, `{"command":"ls","project":"api"}`))
	require.False(t, results[0].IsError, results[0].Content)
	require.Len(t, executor.requests, 1)
	assert.Equal(t, apiDir, executor.requests[0].WorktreePath, "its own worktree")
	assert.Equal(t, f.api.ID, executor.requests[0].ProjectID)
	assert.Equal(t, apiWT.ID, executor.requests[0].WorktreeID)
	assert.Equal(t, f.apiDir, executor.requests[0].ProjectPath, "the project's checkout on the machine")

	executor = &daemonLikeExecutor{}
	results = f.runAs(t, machine, executor, out.ThreadID,
		toolCall(tools.ShellToolName, `{"command":"ls","project":"Test Project"}`))
	require.False(t, results[0].IsError, results[0].Content)
	require.Len(t, executor.requests, 1)
	assert.Equal(t, f.primaryDir, executor.requests[0].WorktreePath, "the primary's main checkout")
	assert.Equal(t, f.project, executor.requests[0].ProjectID)

	executor = &daemonLikeExecutor{}
	results = f.runAs(t, machine, executor, out.ThreadID, toolCall(tools.ShellToolName, `{"command":"ls"}`))
	assert.True(t, results[0].IsError)
	assert.Contains(t, results[0].Content, "this agent works in a workspace of one project")
	assert.Empty(t, executor.requests)
}

func TestChatBranches_ASubAgentInAnAttachedProjectsMainRunsThere(t *testing.T) {
	t.Parallel()
	f, machine := branchGroupChat(t)
	ctx := context.Background()
	branch := f.worktreeOf(t, f.api.ID, "feature", "feat/api", t.TempDir())
	_, err := store.BindChatBranch(ctx, f.h.Repo().ORM(), f.chat, f.api.ID, branch.ID, "")
	require.NoError(t, err)
	main := &db.Worktree{ID: uuid.NewString(), Name: "main", Path: f.apiDir, Branch: "main", ProjectID: f.api.ID, Status: 1, IsMain: true,
		CreatedAt: branch.CreatedAt, UpdatedAt: branch.UpdatedAt, LastActive: branch.LastActive}
	require.NoError(t, rowreads.Of(f.h.Repo()).CreateWorktree(ctx, main))
	out := f.spawnIn(t, "main", "api")
	require.Empty(t, out.Refusal)
	require.Equal(t, main.ID, f.threadWorktree(t, out.ThreadID))

	f.h.CreateTestUserMessage(ctx, f.chat, out.ThreadID)
	driver := runChatProjectsThreadTurn(t, f.h, f.chat, out.ThreadID, true, machine)
	assert.Contains(t, driver.prompts[0], "Your working directory is: "+f.apiDir)
	assert.NotContains(t, driver.prompts[0], "Your working directory is: "+branch.Path)

	executor := &daemonLikeExecutor{}
	results := f.runAs(t, machine, executor, out.ThreadID,
		toolCall(tools.ShellToolName, `{"command":"ls","project":"api"}`))
	require.False(t, results[0].IsError, results[0].Content)
	require.NotEmpty(t, executor.ensures)
	assert.Equal(t, f.apiDir, executor.ensures[0].Path, "batch preflight checks the home project's main checkout")
	require.Len(t, executor.requests, 1)
	assert.Equal(t, f.api.ID, executor.requests[0].ProjectID)
	assert.Equal(t, f.apiDir, executor.requests[0].ProjectPath)
	assert.Equal(t, f.apiDir, executor.requests[0].WorktreePath, "the named call ignores the chat-bound branch")
	assert.Equal(t, main.ID, executor.requests[0].WorktreeID)
	assert.Equal(t, branch.ID, f.attachedBinding(t, f.api.ID), "the chat keeps its branch")
}

// A sub-agent at home in an attached project is told its working directory
// is that project's workspace, and where the primary is.
func TestChatProjectsNote_ASubAgentAtHomeInAnAttachedProject(t *testing.T) {
	t.Parallel()
	projects := homedAt([]chatProject{
		{project: &db.Project{ID: "p", Name: "app"}, primary: true, home: true, value: "app"},
		{project: &db.Project{ID: "q", Name: "api"}, value: "api"},
	}, "q")
	assert.False(t, projects[0].home)
	assert.True(t, projects[1].home)
	assert.Equal(t, "api", homeValue(projects))
	checkouts := []callCheckout{{main: projectcheckout.Target{Path: "/srv/app"}}, {main: projectcheckout.Target{Path: "/srv/api"}}}
	f, _ := groupChat(t)
	act := &CallLLMActivity{repo: catalogpintest.Repo(t, f.h.Repo())}

	note := act.chatProjectsNote(context.Background(), projects, checkouts, nil, groupInBranch, true)
	assert.Contains(t, note, "your working directory above is a workspace of the project api alone")
	assert.Contains(t, note, "api's calls run in this workspace")
	assert.Contains(t, note, "\n- app (the primary): /srv/app", "the primary is reached by its checkout")
	assert.NotContains(t, note, "\n- api: ", "the working directory above")

	unknown := homedAt([]chatProject{
		{project: &db.Project{ID: "p"}, primary: true, home: true},
		{project: &db.Project{ID: "q"}},
	}, "elsewhere")
	assert.True(t, unknown[0].home, "an id that is none of the chat's projects leaves the primary home")
	assert.False(t, unknown[1].home)
}
