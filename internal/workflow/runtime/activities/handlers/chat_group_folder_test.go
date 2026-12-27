// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/groupworkspace"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/projectcheckout"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// groupFolderRouter plays the chat's machine for group_workspace.ensure: it
// keeps what it was sent, and answers with every link ready in folder unless
// respond says otherwise.
type groupFolderRouter struct {
	toolexec.DaemonRouter
	folder  string
	respond func(req groupworkspace.EnsureRequest) (*groupworkspace.EnsureResponse, error)

	mu      sync.Mutex
	ensures []groupworkspace.EnsureRequest
	daemons []string
}

func (r *groupFolderRouter) SendDaemonCommandToDaemon(_ context.Context, _, daemonID, command string, payload []byte, _ int32) ([]byte, error) {
	if command != groupworkspace.EnsureCommand {
		return nil, errors.New("unexpected command " + command)
	}
	var req groupworkspace.EnsureRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.ensures = append(r.ensures, req)
	r.daemons = append(r.daemons, daemonID)
	r.mu.Unlock()
	if r.respond != nil {
		resp, err := r.respond(req)
		if err != nil {
			return nil, err
		}
		return json.Marshal(resp)
	}
	return json.Marshal(allReady(r.folder, req))
}

var errOlderDaemon = toolexec.DaemonReportedFailure(groupworkspace.EnsureCommand, `this machine is running an older version of Reliant that doesn't support "group_workspace.ensure"`)

func allReady(folder string, req groupworkspace.EnsureRequest) *groupworkspace.EnsureResponse {
	resp := &groupworkspace.EnsureResponse{Path: folder}
	for _, l := range req.Links {
		resp.Links = append(resp.Links, groupworkspace.LinkResult{Name: l.Name, Target: l.Target, Status: groupworkspace.LinkReady})
	}
	return resp
}

func (r *groupFolderRouter) sent() []groupworkspace.EnsureRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]groupworkspace.EnsureRequest(nil), r.ensures...)
}

// groupChat is newMultiProjectChat started on a project group, with its
// machine answering group folder ensures.
func groupChat(t *testing.T) (*multiProjectChat, *groupFolderRouter) {
	t.Helper()
	f := newMultiProjectChat(t)
	_, err := f.h.DB().ExecContext(context.Background(), `UPDATE chats SET project_group_id = $1 WHERE id = $2`, uuid.NewString(), f.chat)
	require.NoError(t, err)
	return f, &groupFolderRouter{folder: t.TempDir()}
}

// callWith runs one tool call in the chat on router's machine and returns
// its result and the request the executor received (nil when none did).
func (f *multiProjectChat) callWith(t *testing.T, router toolexec.DaemonRouter, name, input string) (*message.ToolResult, *toolexec.ToolRequest) {
	t.Helper()
	executor := &daemonLikeExecutor{}
	act := NewExecuteToolsActivity(catalogpintest.Repo(t, f.h.Repo()), workspaceRowsOf(f.h.Repo()), toolCallsOf(f.h.Repo()), executor).WithChatProjects(store.NewChatProjectExtStore(f.h.Repo().ORM())).WithDaemonRouter(router)
	call := message.ToolCall{ID: "toolu_" + uuid.NewString(), Name: name, Input: input}
	var output ExecuteToolsOutput
	require.NoError(t, f.h.ExecuteActivity(act.Execute, ExecuteToolsInput{
		ChatID: f.chat, Thread: f.chat, ProjectPath: f.primaryDir, ToolCalls: []message.ToolCall{call},
	}, &output), "the folder never fails the activity")
	require.Len(t, output.ToolResults, 1)
	result := &message.ToolResult{Content: output.ToolResults[0].GetContent(), IsError: output.ToolResults[0].GetIsError()}
	if len(executor.requests) == 0 {
		return result, nil
	}
	require.Len(t, executor.requests, 1)
	return result, executor.requests[0]
}

// A group chat's call that names no project starts in the chat's folder on
// its machine, which the batch set up first with a link per project; the
// request is otherwise the primary's, as before.
func TestGroupFolder_AGroupChatsCallsStartInItsFolder(t *testing.T) {
	t.Parallel()
	f, router := groupChat(t)

	result, req := f.callWith(t, router, tools.ShellToolName, `{"command":"ls"}`)
	require.False(t, result.IsError, result.Content)
	require.NotNil(t, req)
	assert.Equal(t, router.folder, req.GroupFolder)
	assert.Equal(t, f.primaryDir, req.ProjectPath, "the project root is still the primary's checkout")
	assert.Equal(t, f.primaryDir, req.WorktreePath)

	sent := router.sent()
	require.Len(t, sent, 1)
	assert.Equal(t, f.chat, sent[0].ChatID)
	assert.Equal(t, []groupworkspace.Link{{Name: "Test-Project", Target: f.primaryDir}, {Name: "api", Target: f.apiDir}}, sent[0].Links)
	assert.Equal(t, []string{"cloud-box"}, router.daemons, "on the chat's machine")
}

func TestGroupFolder_AdvertisedFolderCannotSilentlyFallBack(t *testing.T) {
	t.Parallel()
	f, router := groupChat(t)
	ctx := context.Background()
	projects := []chatProject{{project: &db.Project{ID: f.project, Name: "Test Project"}, primary: true, value: "Test Project"}, {project: f.api, value: "api"}}
	checkouts := []callCheckout{{main: projectcheckout.Target{Path: f.primaryDir}}, {main: projectcheckout.Target{Path: f.apiDir}}}
	chat, err := store.GetChat(ctx, f.h.Repo().ORM(), f.chat)
	require.NoError(t, err)
	folder, err := ensureGroupFolder(ctx, folderClock{}, router, chat, "u", &toolexec.DaemonSelector{ID: "cloud-box"}, projects, checkouts)
	require.NoError(t, err)
	require.NotNil(t, folder, "turn ensure succeeded")
	for _, dir := range []string{f.primaryDir, folder.path} {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "api"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "api", "file"), []byte("original"), 0o644))
	}
	router.respond = func(groupworkspace.EnsureRequest) (*groupworkspace.EnsureResponse, error) {
		return nil, toolexec.DaemonReportedFailure(groupworkspace.EnsureCommand, "batch ensure failed")
	}
	executor := &daemonLikeExecutor{}
	act := NewExecuteToolsActivity(catalogpintest.Repo(t, f.h.Repo()), workspaceRowsOf(f.h.Repo()), toolCallsOf(f.h.Repo()), executor).WithChatProjects(store.NewChatProjectExtStore(f.h.Repo().ORM())).WithDaemonRouter(router)
	input := (ExecuteToolsInput{ChatID: f.chat, Thread: f.chat, ProjectPath: f.primaryDir, ToolCalls: []message.ToolCall{{ID: "toolu_" + uuid.NewString(), Name: tools.ShellToolName, Input: `{"command":"echo changed > api/file"}`}}}).V3()
	input.Node.GetExecuteTools().ResolvedToolCalls[0].AdvertisedGroupFolder = folder.path
	var output ExecuteToolsOutput
	require.NoError(t, f.h.ExecuteActivity(act.Execute, input, &output))
	require.Len(t, output.ToolResults, 1)
	assert.True(t, output.ToolResults[0].GetIsError())
	assert.Contains(t, output.ToolResults[0].GetContent(), "fresh turn")
	assert.Empty(t, executor.requests, "no call is sent against either candidate path")
	for _, dir := range []string{f.primaryDir, folder.path} {
		data, err := os.ReadFile(filepath.Join(dir, "api", "file"))
		require.NoError(t, err)
		assert.Equal(t, "original", string(data))
	}
}

// `project` keeps routing exactly as before: to the named project's checkout,
// the primary's included, never through the folder.
func TestGroupFolder_ACallThatNamesItsProjectRunsInItsCheckout(t *testing.T) {
	t.Parallel()
	f, router := groupChat(t)

	_, req := f.callWith(t, router, tools.ShellToolName, `{"command":"ls","project":"api"}`)
	require.NotNil(t, req)
	assert.Empty(t, req.GroupFolder)
	assert.Equal(t, f.apiDir, req.WorktreePath)

	_, req = f.callWith(t, router, tools.ShellToolName, `{"command":"ls","project":"Test Project"}`)
	require.NotNil(t, req)
	assert.Empty(t, req.GroupFolder)
	assert.Equal(t, f.primaryDir, req.WorktreePath)
}

// Whatever keeps the folder from being the working directory — a daemon too
// old to know the command, one that cannot link the primary — leaves the call
// exactly as it was before the folder existed, and the call still runs.
func TestGroupFolder_FallsBackToThePrimarysCheckout(t *testing.T) {
	t.Parallel()
	for name, respond := range map[string]func(groupworkspace.EnsureRequest) (*groupworkspace.EnsureResponse, error){
		"older daemon": func(groupworkspace.EnsureRequest) (*groupworkspace.EnsureResponse, error) {
			return nil, errOlderDaemon
		},
		"primary not linked": func(req groupworkspace.EnsureRequest) (*groupworkspace.EnsureResponse, error) {
			resp := allReady("/home/u/.reliant/group-workspaces/x", req)
			resp.Links[0].Status = groupworkspace.LinkFailed
			return resp, nil
		},
		"no path": func(req groupworkspace.EnsureRequest) (*groupworkspace.EnsureResponse, error) {
			resp := allReady("", req)
			return resp, nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, router := groupChat(t)
			router.respond = respond
			result, req := f.callWith(t, router, tools.ShellToolName, `{"command":"ls"}`)
			require.False(t, result.IsError, result.Content)
			require.NotNil(t, req, "the call still runs")
			assert.Empty(t, req.GroupFolder)
			assert.Equal(t, f.primaryDir, req.WorktreePath)
			assert.Len(t, router.sent(), 1)
		})
	}
}

// A chat with attached projects that was not started on a group is left as
// it was: no folder is asked for. A group chat's call naming its primary runs
// in the chat's branch workspace, never through the folder.
func TestGroupFolder_OnlyAGroupChatInItsOwnWorkspace(t *testing.T) {
	t.Parallel()
	t.Run("not a group chat", func(t *testing.T) {
		t.Parallel()
		f := newMultiProjectChat(t)
		router := &groupFolderRouter{folder: t.TempDir()}
		_, req := f.callWith(t, router, tools.ShellToolName, `{"command":"ls"}`)
		require.NotNil(t, req)
		assert.Empty(t, req.GroupFolder)
		assert.Empty(t, router.sent())
	})
	t.Run("branch worktree", func(t *testing.T) {
		t.Parallel()
		f, router := groupChat(t)
		f.h.CreateTestWorktree(context.Background(), f.project, f.chat, t.TempDir())
		_, req := f.callWith(t, router, tools.ShellToolName, `{"command":"ls","project":"Test Project"}`)
		require.NotNil(t, req)
		assert.Empty(t, req.GroupFolder, "a call naming its project runs in that project's workspace")
		assert.NotEmpty(t, router.sent(), "the chat's branch workspace has its folder too")
	})
}

// The prompt of a group chat working from its folder says so: the folder is
// the working directory, each project is an entry in it beside its checkout,
// and the links are links.
func TestChatProjectsNote_DescribesTheGroupFolder(t *testing.T) {
	t.Parallel()
	f, _ := groupChat(t)
	f.attach(t, "docs", "cloud-box", "")
	ctx := context.Background()
	chat, err := store.GetChat(ctx, f.h.Repo().ORM(), f.chat)
	require.NoError(t, err)
	primary, err := store.GetProject(ctx, f.h.Repo().ORM(), f.project)
	require.NoError(t, err)
	projects := chatProjects(ctx, store.NewChatProjectExtStore(f.h.Repo().ORM()), catalogpintest.Repo(t, f.h.Repo()), chat, primary)
	require.Len(t, projects, 3)
	checkouts := []callCheckout{
		{main: projectcheckout.Target{Path: f.primaryDir}},
		{main: projectcheckout.Target{Path: f.apiDir}},
		{missing: errors.New("not here")},
	}
	folder := &groupFolder{path: "/home/u/.reliant/group-workspaces/" + f.chat, names: []string{"Test-Project", "api", "docs"}, ready: []bool{true, true, false}}
	act := &CallLLMActivity{repo: catalogpintest.Repo(t, f.h.Repo())}

	note := act.chatProjectsNote(ctx, projects, checkouts, folder, groupInFolder, false)
	assert.Contains(t, note, "your working directory above is the chat's group folder")
	assert.Contains(t, note, "it is required with `repo` (a repo is inside one project) and on code_context and prove_test")
	assert.Contains(t, note, "Test-Project/README.md is the primary's README")
	assert.Contains(t, note, "`cd Test-Project && git status`")
	assert.Contains(t, note, "\n- Test Project (the primary): ./Test-Project -> "+f.primaryDir)
	assert.Contains(t, note, "\n- api: ./api -> "+f.apiDir)
	assert.Contains(t, note, "\n- docs: not checked out on this chat's machine")

	without := act.chatProjectsNote(ctx, projects, checkouts, nil, groupInPrimary, false)
	assert.Contains(t, without, "omit it for the primary project, which your working directory above belongs to")
	assert.Contains(t, without, "it is required with `repo`")
	assert.Contains(t, without, "\n- api: "+f.apiDir)
	assert.NotContains(t, without, "group folder")
	assert.False(t, strings.Contains(without, "./api"))

	branch := act.chatProjectsNote(ctx, projects, checkouts, nil, groupInBranch, false)
	assert.Contains(t, branch, "your working directory above is a branch workspace of the primary project alone")
	assert.Contains(t, branch, "every file, search and shell call names the project it runs in")

	attached := act.chatProjectsNote(ctx, projects, checkouts, nil, notGroupChat, false)
	assert.NotContains(t, attached, "required", "a chat of attachments is told what it always was")
}

// ensureGroupFolder asks nothing of a chat that is not a group chat, and
// answers nil when the machine cannot help.
func TestEnsureGroupFolder_NilWithoutAGroupChat(t *testing.T) {
	t.Parallel()
	router := &groupFolderRouter{folder: "/f"}
	projects := []chatProject{{project: &db.Project{ID: "p", Name: "a"}, primary: true, value: "a"}, {project: &db.Project{ID: "q", Name: "b"}, value: "b"}}
	checkouts := []callCheckout{{main: projectcheckout.Target{Path: "/a"}}, {main: projectcheckout.Target{Path: "/b"}}}
	sel := &toolexec.DaemonSelector{ID: "m"}

	none, err := ensureGroupFolder(context.Background(), folderClock{}, router, &db.Chat{ID: "c"}, "u", sel, projects, checkouts)
	require.NoError(t, err)
	assert.Nil(t, none)
	assert.Empty(t, router.sent())

	group := "g"
	folder, err := ensureGroupFolder(context.Background(), folderClock{}, router, &db.Chat{ID: "c", ProjectGroupID: &group}, "u", sel, projects, checkouts)
	require.NoError(t, err)
	require.NotNil(t, folder)
	assert.Equal(t, "/f", folder.path)
	assert.Equal(t, []string{"a", "b"}, folder.names)
	assert.Equal(t, []bool{true, true}, folder.ready)
}

// ResolveDaemonIDForSelector answers as the real router does for a chat
// pinned to a machine.
func (r *groupFolderRouter) ResolveDaemonIDForSelector(_ context.Context, _ string, sel *toolexec.DaemonSelector) (string, error) {
	if sel != nil && sel.ID != "" {
		return sel.ID, nil
	}
	return testMachine, nil
}

func (r *groupFolderRouter) ResolveDaemonID(context.Context, string) (string, error) {
	return testMachine, nil
}

// A group chat's turn asks its machine for the folder, and the prompt states
// the folder as the working directory, with each project's entry beside its
// checkout. A machine that cannot make it leaves the prompt as it was: the
// primary's checkout, and the plain projects note.
func TestCallLLM_AGroupChatsPromptWorksFromItsFolder(t *testing.T) {
	t.Parallel()
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx := context.Background()
	user := uuid.NewString()
	primaryDir := t.TempDir()
	project := h.CreateTestProjectWithPath(ctx, uuid.NewString(), user, primaryDir)
	chat := h.CreateTestChat(ctx, uuid.NewString(), project.ID, user)
	h.CreateTestUserMessage(ctx, chat.ID, chat.ID)
	machine := testMachine
	require.NoError(t, store.UpdateChatActiveDaemon(ctx, h.Repo().ORM(), chat.ID, &machine))
	apiDir := t.TempDir()
	api := &db.Project{ID: uuid.NewString(), UserID: user, Name: "api", Path: apiDir}
	require.NoError(t, rowreads.Of(h.Repo()).CreateProject(ctx, api))
	installTestCheckout(t, h.Repo(), api.ID, user, apiDir)
	require.NoError(t, store.AttachChatProject(ctx, h.Repo().ORM(), &core.ChatProject{ChatID: chat.ID, ProjectID: api.ID, DaemonID: &machine, CreatedAt: time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)}))
	_, err := h.DB().ExecContext(ctx, `UPDATE chats SET project_group_id = $1 WHERE id = $2`, uuid.NewString(), chat.ID)
	require.NoError(t, err)

	folder := "/home/u/.reliant/group-workspaces/" + chat.ID
	router := &groupFolderRouter{folder: folder}
	driver := runChatProjectsTurn(t, h, chat.ID, true, router)
	assert.Contains(t, driver.prompts[0], "Your working directory is: "+folder)
	assert.NotContains(t, driver.prompts[0], "Your working directory is: "+primaryDir)
	prompt := strings.Join(driver.prompts, "\n")
	assert.Contains(t, prompt, "your working directory above is the chat's group folder")
	assert.Contains(t, prompt, "- Test Project (the primary): ./Test-Project -> "+primaryDir)
	assert.Contains(t, prompt, "- api: ./api -> "+apiDir)
	assert.Contains(t, prompt, "it is required with `repo`")
	var view struct {
		Properties map[string]struct {
			Description string `json:"description"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	require.NoError(t, json.Unmarshal([]byte(driver.schemas[tools.ToolView]), &view))
	assert.Contains(t, view.Properties[tools.ProjectParam].Description, "Required with `repo`")
	assert.Contains(t, view.Properties[tools.ProjectParam].Description, "the chat's group folder")
	assert.NotContains(t, view.Required, tools.ProjectParam, "a path-only call may omit it")
	sent := router.sent()
	require.Len(t, sent, 1)
	assert.Equal(t, []groupworkspace.Link{{Name: "Test-Project", Target: primaryDir}, {Name: "api", Target: apiDir}}, sent[0].Links)

	router.respond = func(groupworkspace.EnsureRequest) (*groupworkspace.EnsureResponse, error) {
		return nil, errOlderDaemon
	}
	fallback := runChatProjectsTurn(t, h, chat.ID, true, router)
	assert.Contains(t, fallback.prompts[0], "Your working directory is: "+primaryDir)
	prompt = strings.Join(fallback.prompts, "\n")
	assert.Contains(t, prompt, "omit it for the primary project, which your working directory above belongs to")
	assert.Contains(t, prompt, "- api: "+apiDir)
	assert.NotContains(t, prompt, "group folder")
}

// Only calls that start in the folder need it: one that names its project,
// the primary included, runs in that project's workspace whatever became of
// the folder. The machine says it has none, or gives no answer.
func TestGroupFolder_ACallThatNamesItsProjectDoesNotNeedTheFolder(t *testing.T) {
	t.Parallel()
	for name, failure := range map[string]error{
		"no folder": toolexec.DaemonReportedFailure(groupworkspace.EnsureCommand, "batch ensure failed"),
		"no answer": toolexec.ErrDaemonReconnecting,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, router := groupChat(t)
			router.respond = failingEnsure(failure)
			named := func(project string) message.ToolCall {
				return message.ToolCall{ID: "toolu_" + uuid.NewString(), Name: tools.ShellToolName, Input: `{"command":"ls","project":"` + project + `"}`}
			}
			executor := &daemonLikeExecutor{}
			var clock fakeFolderClock
			out := folderBatch(t, f, router, &clock, executor, shellCall(), named("Test Project"), named("api"))

			assert.True(t, out.ToolResults[0].GetIsError(), "the call made for the folder is refused")
			var ranIn []string
			for i, result := range out.ToolResults[1:] {
				assert.False(t, result.GetIsError(), "call %d: %s", i+1, result.GetContent())
			}
			for _, req := range executor.requests {
				assert.Empty(t, req.GroupFolder)
				ranIn = append(ranIn, req.WorktreePath)
			}
			assert.ElementsMatch(t, []string{f.primaryDir, f.apiDir}, ranIn)
		})
	}
}

// A workspace missing one of its nested checkouts is still where the chat
// works, and its folder still links it: the turn states the folder, so the
// batch must have it too, or every call of every turn is refused.
func TestGroupFolder_AnIncompleteWorkspaceKeepsTheFolder(t *testing.T) {
	t.Parallel()
	f, router := groupChat(t)
	executor := &daemonLikeExecutor{ensure: func(req toolexec.WorkspaceEnsureRequest) (*toolexec.WorkspaceEnsureResponse, error) {
		return &toolexec.WorkspaceEnsureResponse{Status: toolexec.WorkspaceIncomplete, Path: req.Path, Detail: "a nested checkout is missing"}, nil
	}}
	var clock fakeFolderClock
	out := folderBatch(t, f, router, &clock, executor, shellCall())
	require.False(t, out.ToolResults[0].GetIsError(), out.ToolResults[0].GetContent())
	require.Len(t, executor.requests, 1)
	assert.Equal(t, router.folder, executor.requests[0].GroupFolder)
}
