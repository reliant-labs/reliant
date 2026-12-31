// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/groupworkspace"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/projectcheckout"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// branchMachine is the group chat's machine, answering the folder's ensures
// (groupFolderRouter) and checking out the branch workspaces it is asked
// for, each in a directory of its own.
type branchMachine struct {
	*groupFolderRouter
	t *testing.T

	mu      sync.Mutex
	creates []map[string]any
	dirs    []string
}

func (m *branchMachine) SendDaemonCommandToDaemon(ctx context.Context, userID, daemonID, command string, payload []byte, timeoutMs int32) ([]byte, error) {
	if command != "worktree.create" {
		return m.groupFolderRouter.SendDaemonCommandToDaemon(ctx, userID, daemonID, command, payload, timeoutMs)
	}
	var req map[string]any
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, err
	}
	dir := m.t.TempDir()
	m.mu.Lock()
	m.creates = append(m.creates, req)
	m.dirs = append(m.dirs, dir)
	m.mu.Unlock()
	return json.Marshal(map[string]any{"success": true, "worktree_path": dir, "base_branch": "main"})
}

func (m *branchMachine) created() ([]map[string]any, []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]map[string]any(nil), m.creates...), append([]string(nil), m.dirs...)
}

// branchGroupChat is groupChat whose projects are one repository each and
// whose machine makes branch workspaces.
func branchGroupChat(t *testing.T) (*multiProjectChat, *branchMachine) {
	t.Helper()
	f, router := groupChat(t)
	ctx := context.Background()
	for _, id := range []string{f.project, f.api.ID} {
		require.NoError(t, rowreads.Of(f.h.Repo()).CreateRepo(ctx, &core.Repo{ID: uuid.NewString(), ProjectID: id, Name: "root"}))
	}
	return f, &branchMachine{groupFolderRouter: router, t: t}
}

// callOn runs one tool call in the chat on machine, with what makes branch
// workspaces wired, and returns its result and the request the executor
// received (nil when none did).
func (f *multiProjectChat) callOn(t *testing.T, machine *branchMachine, name, input string) (*message.ToolResult, *toolexec.ToolRequest) {
	t.Helper()
	executor := &daemonLikeExecutor{}
	act := NewExecuteToolsActivity(rowreads.WithRepo(f.h.Repo()), workspaceRowsOf(f.h.Repo()), toolCallsOf(f.h.Repo()), executor).
		WithChatProjects(store.NewChatProjectExtStore(f.h.Repo().ORM())).
		WithDaemonRouter(machine).
		WithChatBranches(NewChatBranchStore(rowreads.WithRepo(f.h.Repo()), store.NewChatProjectExtStore(f.h.Repo().ORM())))
	act.triggers = NewTriggerReads(f.h.Repo().ORM())
	call := message.ToolCall{ID: "toolu_" + uuid.NewString(), Name: name, Input: input}
	var output ExecuteToolsOutput
	require.NoError(t, f.h.ExecuteActivity(act.Execute, ExecuteToolsInput{
		ChatID: f.chat, Thread: f.chat, ProjectPath: f.primaryDir, ToolCalls: []message.ToolCall{call},
	}, &output), "a branch workspace never fails the activity")
	require.Len(t, output.ToolResults, 1)
	result := &message.ToolResult{Content: output.ToolResults[0].GetContent(), IsError: output.ToolResults[0].GetIsError()}
	if len(executor.requests) == 0 {
		return result, nil
	}
	require.Len(t, executor.requests, 1)
	return result, executor.requests[0]
}

func (f *multiProjectChat) attachedBinding(t *testing.T, projectID string) string {
	t.Helper()
	attached, err := store.NewChatProjectExtStore(f.h.Repo().ORM()).ListChatProjectsForChat(context.Background(), f.chat)
	require.NoError(t, err)
	for _, cp := range attached {
		if cp.ProjectID == projectID {
			return ptrValue(cp.WorktreeID)
		}
	}
	t.Fatalf("project %s is not attached", projectID)
	return ""
}

// The first edit in a project of a chat that works on branches makes that
// project's branch workspace — the name and branch of the chat's other one —
// binds it to the chat, links it into the folder in place of the project's
// main checkout, and runs there; the next edit runs there too, and makes
// nothing.
func TestChatBranches_TheFirstEditInAProjectMakesItsBranchWorkspace(t *testing.T) {
	t.Parallel()
	f, machine := branchGroupChat(t)
	primaryBranch := t.TempDir()
	f.h.CreateTestWorktree(context.Background(), f.project, f.chat, primaryBranch)

	result, req := f.callOn(t, machine, tools.ToolEdit, `{"file_path":"a.go","old_string":"a","new_string":"b","project":"api"}`)
	require.False(t, result.IsError, result.Content)
	require.NotNil(t, req)
	creates, dirs := machine.created()
	require.Len(t, creates, 1)
	assert.Equal(t, f.apiDir, creates[0]["project_path"], "checked out from the project's main checkout")
	assert.Equal(t, "test-branch", creates[0]["branch"], "the chat's branch name")
	assert.Equal(t, dirs[0], req.WorktreePath, "the edit ran in the new branch workspace")
	assert.Equal(t, f.api.ID, req.ProjectID)
	assert.NotContains(t, req.ToolInput, `"project"`)
	assert.Contains(t, result.Content, "[Branch workspace made]")
	assert.Contains(t, result.Content, "branch `test-branch`")

	bound := f.attachedBinding(t, f.api.ID)
	require.NotEmpty(t, bound)
	assert.Equal(t, bound, req.WorktreeID)
	wt, err := workspaceRowsOf(f.h.Repo()).GetWorktree(context.Background(), bound)
	require.NoError(t, err)
	assert.Equal(t, "Test Worktree", wt.Name, "the chat's other branch workspace's name")
	assert.Equal(t, f.api.ID, wt.ProjectID)

	sent := machine.sent()
	require.NotEmpty(t, sent)
	assert.Equal(t, []groupworkspace.Link{{Name: "Test-Project", Target: primaryBranch}, {Name: "api", Target: dirs[0]}}, sent[len(sent)-1].Links,
		"the folder links each project's branch workspace")

	result, req = f.callOn(t, machine, tools.ToolWrite, `{"file_path":"b.go","content":"x","project":"api"}`)
	require.False(t, result.IsError, result.Content)
	require.NotNil(t, req)
	assert.Equal(t, dirs[0], req.WorktreePath)
	assert.NotContains(t, result.Content, "[Branch workspace made]")
	creates, _ = machine.created()
	assert.Len(t, creates, 1, "made once")

	result, req = f.callOn(t, machine, tools.ToolView, `{"file_path":"a.go","project":"api"}`)
	require.False(t, result.IsError, result.Content)
	require.NotNil(t, req)
	assert.Equal(t, dirs[0], req.WorktreePath, "a read runs in the branch workspace too")
}

// While the chat works on branches an edit names its project, and one that
// does not is refused before it runs; reads and commands still start in the
// folder, which links the primary's branch workspace.
func TestChatBranches_AnEditNamesItsProjectWhileTheChatWorksOnBranches(t *testing.T) {
	t.Parallel()
	f, machine := branchGroupChat(t)
	primaryBranch := t.TempDir()
	f.h.CreateTestWorktree(context.Background(), f.project, f.chat, primaryBranch)

	result, req := f.callOn(t, machine, tools.ToolWrite, `{"file_path":"api/b.go","content":"x"}`)
	assert.Nil(t, req, "nothing ran")
	assert.True(t, result.IsError)
	assert.Contains(t, result.Content, "this chat works on branches, one per project, and an edit names the project whose branch it changes")

	result, req = f.callOn(t, machine, tools.ShellToolName, `{"command":"ls"}`)
	require.False(t, result.IsError, result.Content)
	require.NotNil(t, req)
	assert.Equal(t, machine.folder, req.GroupFolder)
	assert.Equal(t, primaryBranch, req.WorktreePath)
	creates, _ := machine.created()
	assert.Empty(t, creates, "a shell command never makes a branch")
}

// A group chat that does not work on branches edits its projects' main
// checkouts, as before: nothing is made.
func TestChatBranches_AChatNotOnBranchesEditsTheMainCheckouts(t *testing.T) {
	t.Parallel()
	f, machine := branchGroupChat(t)

	result, req := f.callOn(t, machine, tools.ToolEdit, `{"file_path":"a.go","old_string":"a","new_string":"b","project":"api"}`)
	require.False(t, result.IsError, result.Content)
	require.NotNil(t, req)
	assert.Equal(t, f.apiDir, req.WorktreePath)
	creates, _ := machine.created()
	assert.Empty(t, creates)
	assert.Empty(t, f.attachedBinding(t, f.api.ID))
}

// A chat that came to work on branches through another project makes its
// primary's branch workspace on the primary's first edit: the chat's own
// worktree, as for any chat.
func TestChatBranches_ThePrimarysFirstEditMakesTheChatsWorktree(t *testing.T) {
	t.Parallel()
	f, machine := branchGroupChat(t)
	ctx := context.Background()
	apiBranch := t.TempDir()
	wt := &db.Worktree{ID: "wt-" + uuid.NewString(), Name: "feature", Path: apiBranch, Branch: "feat/x", BaseBranch: "main", ProjectID: f.api.ID, Status: 1,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(), LastActive: time.Now().UTC()}
	require.NoError(t, rowreads.Of(f.h.Repo()).CreateWorktree(ctx, wt))
	_, err := store.BindChatBranch(ctx, f.h.Repo().ORM(), f.chat, f.api.ID, wt.ID, "")
	require.NoError(t, err)

	result, req := f.callOn(t, machine, tools.ToolWrite, `{"file_path":"b.go","content":"x","project":"Test Project"}`)
	require.False(t, result.IsError, result.Content)
	require.NotNil(t, req)
	creates, dirs := machine.created()
	require.Len(t, creates, 1)
	assert.Equal(t, f.primaryDir, creates[0]["project_path"])
	assert.Equal(t, "feat/x", creates[0]["branch"])
	assert.Equal(t, dirs[0], req.WorktreePath)
	assert.Equal(t, f.project, req.ProjectID)

	chat, err := store.GetChat(ctx, f.h.Repo().ORM(), f.chat)
	require.NoError(t, err)
	require.NotNil(t, chat.WorktreeID)
	assert.Equal(t, req.WorktreeID, *chat.WorktreeID, "the primary's branch workspace is the chat's worktree")
}

// The worktree tool takes `project` in a group chat: it acts on that
// project's worktrees, and the one its create makes becomes the chat's
// branch workspace of the project, unless the chat has one there already.
func TestChatBranches_TheWorktreeToolBindsWhatItCreatesWithProject(t *testing.T) {
	t.Parallel()
	f, machine := branchGroupChat(t)
	ctx := context.Background()
	// What the tool would have created (the test's executor only records).
	made := &db.Worktree{ID: "wt-" + uuid.NewString(), Name: "feature", Path: t.TempDir(), Branch: "feat/x", BaseBranch: "main", ProjectID: f.api.ID, Status: 1,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(), LastActive: time.Now().UTC()}
	require.NoError(t, rowreads.Of(f.h.Repo()).CreateWorktree(ctx, made))

	result, req := f.callOn(t, machine, tools.ToolWorktree, `{"action":"create","name":"feature","project":"api"}`)
	require.False(t, result.IsError, result.Content)
	require.NotNil(t, req)
	assert.Equal(t, f.api.ID, req.ProjectID, "the project's worktrees")
	assert.Equal(t, f.apiDir, req.ProjectPath)
	assert.JSONEq(t, `{"action":"create","name":"feature"}`, req.ToolInput)
	assert.Contains(t, result.Content, `"feature" is now this chat's branch workspace of "api"`)
	assert.Equal(t, made.ID, f.attachedBinding(t, f.api.ID))

	other := &db.Worktree{ID: "wt-" + uuid.NewString(), Name: "second", Path: t.TempDir(), Branch: "feat/y", BaseBranch: "main", ProjectID: f.api.ID, Status: 1,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(), LastActive: time.Now().UTC()}
	require.NoError(t, rowreads.Of(f.h.Repo()).CreateWorktree(ctx, other))
	result, _ = f.callOn(t, machine, tools.ToolWorktree, `{"action":"create","name":"second","project":"api"}`)
	require.False(t, result.IsError, result.Content)
	assert.Contains(t, result.Content, `This chat's branch workspace of "api" stays "feature"`)
	assert.Equal(t, made.ID, f.attachedBinding(t, f.api.ID))

	// Without `project`: the primary's worktrees, and nothing is bound.
	result, req = f.callOn(t, machine, tools.ToolWorktree, `{"action":"list"}`)
	require.False(t, result.IsError, result.Content)
	require.NotNil(t, req)
	assert.Equal(t, f.project, req.ProjectID)
}

// An archived binding is no branch workspace: the chat's next edit there
// makes a new one in its place.
func TestChatBranches_AnArchivedBranchWorkspaceIsMadeAgain(t *testing.T) {
	t.Parallel()
	f, machine := branchGroupChat(t)
	ctx := context.Background()
	// The attached branch is the chat's only branch binding.
	old := &db.Worktree{ID: "wt-" + uuid.NewString(), Name: "old", Path: t.TempDir(), Branch: "old-branch", BaseBranch: "main", ProjectID: f.api.ID, Status: 1,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(), LastActive: time.Now().UTC()}
	require.NoError(t, rowreads.Of(f.h.Repo()).CreateWorktree(ctx, old))
	_, err := store.BindChatBranch(ctx, f.h.Repo().ORM(), f.chat, f.api.ID, old.ID, "")
	require.NoError(t, err)
	require.NoError(t, rowreads.Of(f.h.Repo()).ArchiveWorktree(ctx, old.ID))

	result, req := f.callOn(t, machine, tools.ToolWrite, `{"file_path":"b.go","content":"x","project":"api"}`)
	require.False(t, result.IsError, result.Content)
	require.NotNil(t, req)
	_, dirs := machine.created()
	require.Len(t, dirs, 1)
	assert.Equal(t, dirs[0], req.WorktreePath)
	assert.NotEqual(t, old.ID, f.attachedBinding(t, f.api.ID))
}

// The prompt of a group chat that works on branches says so: edits name their
// project, each project's entry links its branch workspace, and one without
// is still its main checkout. One that does not is told how to start.
func TestChatBranches_ForeignBranchIsNotLinkedEvenWhenItsPathExists(t *testing.T) {
	t.Parallel()
	f, machine := branchGroupChat(t)
	ctx := context.Background()
	owner := "foreign-box"
	_, err := f.h.DB().ExecContext(ctx, `INSERT INTO daemons (id, user_id, name) VALUES ($1, $2, 'foreign')`, owner, f.api.UserID)
	require.NoError(t, err)
	wt := &db.Worktree{ID: uuid.NewString(), Name: "foreign", Path: t.TempDir(), Branch: "feat/x", BaseBranch: "main", ProjectID: f.api.ID, DaemonID: &owner, Status: 1,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(), LastActive: time.Now().UTC()}
	require.NoError(t, rowreads.Of(f.h.Repo()).CreateWorktree(ctx, wt))
	_, err = store.BindChatBranch(ctx, f.h.Repo().ORM(), f.chat, f.api.ID, wt.ID, "")
	require.NoError(t, err)

	result, req := f.callOn(t, machine, tools.ShellToolName, `{"command":"ls"}`)
	require.False(t, result.IsError, result.Content)
	require.NotNil(t, req)
	assert.Equal(t, machine.folder, req.GroupFolder)
	sent := machine.sent()
	require.NotEmpty(t, sent)
	for _, ensure := range sent {
		assert.Equal(t, []groupworkspace.Link{{Name: "Test-Project", Target: f.primaryDir}}, ensure.Links,
			"the foreign branch is omitted, not replaced with main, even though its path exists")
	}
	result, req = f.callOn(t, machine, tools.ToolView, `{"file_path":"a.go","project":"api"}`)
	assert.Nil(t, req)
	assert.True(t, result.IsError)
	assert.Contains(t, result.Content, "lives on machine foreign-box")
}

func TestChatBranches_PrimaryWorktreeCreationRelinksBeforeNextCall(t *testing.T) {
	t.Parallel()
	f, machine := branchGroupChat(t)
	ctx := context.Background()
	made := &db.Worktree{ID: uuid.NewString(), Name: "feature", Path: t.TempDir(), Branch: "feat/x", BaseBranch: "main", ProjectID: f.project, Status: 1,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(), LastActive: time.Now().UTC()}
	require.NoError(t, rowreads.Of(f.h.Repo()).CreateWorktree(ctx, made))
	executor := &daemonLikeExecutor{}
	act := NewExecuteToolsActivity(rowreads.WithRepo(f.h.Repo()), workspaceRowsOf(f.h.Repo()), toolCallsOf(f.h.Repo()), executor).
		WithChatProjects(store.NewChatProjectExtStore(f.h.Repo().ORM())).WithDaemonRouter(machine).
		WithChatBranches(NewChatBranchStore(rowreads.WithRepo(f.h.Repo()), store.NewChatProjectExtStore(f.h.Repo().ORM())))
	act.triggers = NewTriggerReads(f.h.Repo().ORM())
	// Calls in Execute run concurrently. Exercise a call that starts after
	// create completes, keeping the same batch context and original run path.
	ctx = withBatchGroupFolder(ctx, machine.folder)
	tec, blocked := act.loadToolExecutionContext(ctx, f.chat, f.chat, tools.ToolWorktree,
		`{"action":"create","name":"feature","project":"Test Project"}`, "create", f.primaryDir)
	require.Empty(t, blocked)
	_, blocked = act.routeCallProject(ctx, tec)
	require.Empty(t, blocked)
	result := act.bindCreatedWorktree(ctx, tec, message.ToolResult{Content: "created"})
	assert.Contains(t, result.Content, `"feature" is now this chat's branch workspace`)
	sent := machine.sent()
	require.Len(t, sent, 1)
	assert.Equal(t, made.Path, sent[0].Links[0].Target, "the immediate relink uses the newly bound primary")
	next, blocked := act.loadToolExecutionContext(ctx, f.chat, f.chat, tools.ShellToolName, `{"command":"ls"}`, "shell", f.primaryDir)
	require.Empty(t, blocked)
	next.groupFolder = machine.folder
	_, blocked = act.routeCallProject(ctx, next)
	require.Empty(t, blocked)
	req := next.buildToolRequest()
	assert.Equal(t, made.Path, req.WorktreePath)
	assert.Equal(t, machine.folder, callGroupFolder(ctx, next))

	for _, tc := range []struct {
		name, path, want string
	}{
		{"creation checkout", f.primaryDir, ""},
		{"machine checkout", next.checkout.main.Path, ""},
		{"no run path", "", ""},
		{"checkout subdirectory", f.primaryDir + "/src", f.primaryDir + "/src"},
		{"branch root", made.Path, made.Path},
		{"branch subdirectory", made.Path + "/src", made.Path + "/src"},
		{"explicit run path", "/another/workspace", "/another/workspace"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, groupRunPath(next.chat, tc.path, next.checkout, made.Path))
			assert.Equal(t, tc.path, groupRunPath(next.chat, tc.path, next.checkout, ""), "without a branch the run path is unchanged")
			assert.Equal(t, tc.path, groupRunPath(&db.Chat{}, tc.path, next.checkout, made.Path), "single-project chats are unchanged")
		})
	}
}

func TestChatProjectsNote_DescribesTheChatsBranches(t *testing.T) {
	t.Parallel()
	api := &db.Project{ID: "q", Name: "api"}
	projects := []chatProject{
		{project: &db.Project{ID: "p", Name: "app"}, primary: true, value: "app", branch: &db.Worktree{ID: "w", Path: "/wt/app", Branch: "feat/x"}},
		{project: api, value: "api"},
	}
	checkouts := []callCheckout{{main: projectcheckout.Target{Path: "/srv/app"}}, {main: projectcheckout.Target{Path: "/srv/api"}}}
	folder := &groupFolder{path: "/home/u/.reliant/group-workspaces/c", names: []string{"app", "api"}, ready: []bool{true, true}}
	f, _ := groupChat(t)
	act := &CallLLMActivity{repo: catalogpintest.Repo(t, f.h.Repo())}

	note := act.chatProjectsNote(context.Background(), projects, checkouts, folder, groupInFolder, true)
	assert.Contains(t, note, "This chat works on branches, one per project, made on demand")
	assert.Contains(t, note, "\n- app (the primary): ./app -> /wt/app (this chat's branch workspace, branch `feat/x`)")
	assert.Contains(t, note, "\n- api: ./api -> /srv/api (main checkout: no branch workspace yet)")

	projects[0].branch = nil
	note = act.chatProjectsNote(context.Background(), projects, checkouts, folder, groupInFolder, true)
	assert.Contains(t, note, "To work on branches instead, create one project's branch workspace with the worktree tool")
	assert.NotContains(t, note, "no branch workspace yet")
}
