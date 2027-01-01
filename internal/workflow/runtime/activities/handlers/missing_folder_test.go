// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/osutil"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// diskEnsure answers worktree.ensure from this disk, for folders that cannot
// be recreated: the folder, else the main checkout, else elsewhere — "" for a
// daemon that names no folder, a directory for an older one.
func diskEnsure(elsewhere string) func(toolexec.WorkspaceEnsureRequest) (*toolexec.WorkspaceEnsureResponse, error) {
	return func(req toolexec.WorkspaceEnsureRequest) (*toolexec.WorkspaceEnsureResponse, error) {
		if osutil.ValidateWorkingDir(req.Path) == nil {
			return &toolexec.WorkspaceEnsureResponse{Status: toolexec.WorkspacePresent, Path: req.Path}, nil
		}
		resp := &toolexec.WorkspaceEnsureResponse{Status: toolexec.WorkspaceFallback, Path: elsewhere, Detail: "the project's repository is missing on this machine"}
		if req.FallbackPath != "" && osutil.ValidateWorkingDir(req.FallbackPath) == nil {
			resp.Path = req.FallbackPath
		}
		if resp.Path != "" {
			resp.Notice = &toolexec.WorkspaceNotice{Kind: toolexec.NoticeFallback, WorkspacePath: req.Path, RunningIn: resp.Path, Branch: req.Branch, Reason: resp.Detail}
		}
		return resp, nil
	}
}

func writeCall() message.ToolCall {
	return toolCall(tools.ToolWrite, `{"file_path":"notes.md","content":"x"}`)
}

// A chat whose folder and main checkout are both gone: no machine call is
// dispatched, whichever answer the daemon gives, and the rest of the batch
// runs. The refusal is not said once: every batch gets it. Once a folder is
// back the next batch runs there.
func TestExecuteTools_NothingRunsWhenTheMainCheckoutIsMissingToo(t *testing.T) {
	t.Parallel()
	for name, elsewhere := range map[string]string{"daemon that names no folder": "", "daemon that answers with the home directory": os.TempDir()} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setupWorkspaceRecoveryFixture(t)
			t.Cleanup(f.h.Cleanup)
			require.NoError(t, os.RemoveAll(f.projectPath))
			executor := &daemonLikeExecutor{ensure: diskEnsure(elsewhere)}

			for range 2 {
				out := f.run(t, executor, bashCall("pwd"), writeCall(), toolCall(tools.ToolWebSearch, `{"query":"x"}`))
				require.Len(t, out.ToolResults, 3)
				for _, result := range out.ToolResults[:2] {
					assert.True(t, result.GetIsError())
					text := result.GetContent()
					assert.Contains(t, text, "Nothing ran")
					assert.Contains(t, text, f.workspace)
					assert.Contains(t, text, f.projectPath)
					assert.Contains(t, text, "machine daemon-o", "names the machine")
					assert.NotContains(t, text, "wait_for_machine")
				}
				assert.False(t, out.ToolResults[2].GetIsError(), out.ToolResults[2].GetContent())
			}
			require.Len(t, executor.requests, 2, "only the calls that need no machine were dispatched")
			for _, req := range executor.requests {
				assert.Equal(t, tools.ToolWebSearch, req.ToolName)
			}

			executor.requests = nil
			require.NoError(t, os.MkdirAll(f.projectPath, 0o755))
			out := f.run(t, executor, bashCall("pwd"))
			require.False(t, out.ToolResults[0].GetIsError(), out.ToolResults[0].GetContent())
			require.Len(t, executor.requests, 1)
			assert.Equal(t, f.projectPath, executor.requests[0].WorktreePath, "the main checkout is back: calls run there, as before")
			assert.Contains(t, out.ToolResults[0].GetContent(), "main checkout")

			executor.requests = nil
			require.NoError(t, os.MkdirAll(f.workspace, 0o755))
			out = f.run(t, executor, bashCall("pwd"))
			require.False(t, out.ToolResults[0].GetIsError(), out.ToolResults[0].GetContent())
			assert.Equal(t, f.workspace, executor.requests[0].WorktreePath)
		})
	}
}

// A chat on the main checkout, with a colon in the folder's name: refused
// while the folder is gone, and running again in that folder once it is back.
func TestExecuteTools_AMissingMainCheckoutIsRefusedUntilItIsBack(t *testing.T) {
	t.Parallel()
	f := newChatCheckoutFixture(t)
	dir := filepath.Join(t.TempDir(), "shop: v2 10:30")
	f.machine(t, "cloud-box", dir)
	f.pin(t, "cloud-box")
	executor := &daemonLikeExecutor{ensure: diskEnsure(os.TempDir())}

	result := f.run(t, executor)
	assert.True(t, result.GetIsError())
	assert.Contains(t, result.GetContent(), "Nothing ran: the project's folder, "+dir+", does not exist on")
	assert.NotContains(t, result.GetContent(), "workspace")
	assert.Empty(t, executor.requests)

	require.NoError(t, os.Mkdir(dir, 0o755))
	result = f.run(t, executor)
	require.False(t, result.GetIsError(), result.GetContent())
	assert.Equal(t, dir, executor.requests[0].WorktreePath)
}

// The app's clone may land in another folder than the one that went missing.
// The machine's record moves with it, and an open chat's next batch follows.
func TestExecuteTools_AfterACloneIntoAnotherFolderTheChatRunsThere(t *testing.T) {
	t.Parallel()
	f := newChatCheckoutFixture(t)
	ctx := context.Background()
	old, fresh := filepath.Join(t.TempDir(), "shop"), t.TempDir()
	f.machine(t, "cloud-box", old)
	f.pin(t, "cloud-box")
	executor := &daemonLikeExecutor{ensure: diskEnsure("")}
	run := func(runPath string) *ExecuteToolsOutput {
		executor.requests = nil
		var out ExecuteToolsOutput
		require.NoError(t, f.h.ExecuteActivity(NewExecuteToolsActivity(rowreads.WithRepo(f.h.Repo()), workspaceRowsOf(f.h.Repo()), toolCallsOf(f.h.Repo()), executor).Execute,
			ExecuteToolsInput{ChatID: f.chat, Thread: f.chat, ProjectPath: runPath, ToolCalls: []message.ToolCall{bashCall("pwd")}}, &out))
		return &out
	}
	assert.True(t, run(old).ToolResults[0].GetIsError())
	assert.Empty(t, executor.requests)

	require.NoError(t, rowreads.Of(f.h.Repo()).UpsertQueuedProjectDaemon(ctx, f.project, "cloud-box", fresh, nil, "req-1", nil))
	out := run(old)
	assert.True(t, out.ToolResults[0].GetIsError())
	assert.Contains(t, out.ToolResults[0].GetContent(), "still being cloned")
	assert.Empty(t, executor.requests)

	require.NoError(t, rowreads.Of(f.h.Repo()).UpsertProjectDaemon(ctx, f.project, "cloud-box", fresh, nil))
	// A run in flight still carries the old folder, the creation path or none.
	for _, runPath := range []string{old, f.creationDir, ""} {
		out = run(runPath)
		require.False(t, out.ToolResults[0].GetIsError(), out.ToolResults[0].GetContent())
		require.Len(t, executor.requests, 1)
		assert.Equal(t, fresh, executor.requests[0].WorktreePath, "run path %q", runPath)
	}
}

// A project whose folder IS the user's home directory runs there: it is the
// project's, not a place calls were moved to.
func TestExecuteTools_AProjectThatIsTheHomeDirectoryRuns(t *testing.T) {
	t.Parallel()
	f := setupWorkspaceRecoveryFixture(t)
	t.Cleanup(f.h.Cleanup)
	executor := &daemonLikeExecutor{ensure: diskEnsure(f.projectPath)}
	out := f.run(t, executor, bashCall("pwd"))
	require.False(t, out.ToolResults[0].GetIsError(), out.ToolResults[0].GetContent())
	assert.Equal(t, f.projectPath, executor.requests[0].WorktreePath)
}

// An attached project's folder is not the one the batch checked: its calls
// are refused on their own, a write included, and the primary's still run.
func TestChatBranches_AMissingAttachedFolderIsRefusedAlone(t *testing.T) {
	t.Parallel()
	f, machine := branchGroupChat(t)
	require.NoError(t, os.RemoveAll(f.apiDir))
	executor := &daemonLikeExecutor{ensure: diskEnsure(os.TempDir())}

	results := f.runAs(t, machine, executor, f.chat,
		toolCall(tools.ToolWrite, `{"file_path":"a.go","content":"x","project":"api"}`),
		toolCall(tools.ToolView, `{"file_path":"a.go","project":"api"}`),
		toolCall(tools.ToolView, `{"file_path":"a.go","project":"Test Project"}`))
	for _, r := range results[:2] {
		assert.True(t, r.IsError)
		assert.Contains(t, r.Content, `the folder of the attached project "api", `+f.apiDir)
		assert.Contains(t, r.Content, "Calls to the chat's other projects still run")
	}
	assert.False(t, results[2].IsError, results[2].Content)
	require.Len(t, executor.requests, 1)
	assert.Equal(t, f.primaryDir, executor.requests[0].WorktreePath)

	require.NoError(t, os.Mkdir(f.apiDir, 0o755))
	results = f.runAs(t, machine, executor, f.chat, toolCall(tools.ToolView, `{"file_path":"a.go","project":"api"}`))
	assert.False(t, results[0].IsError, results[0].Content)
}

// The other way round: the primary's folder is gone, and a call that names
// the attached project runs.
func TestChatBranches_AMissingPrimaryFolderLeavesAttachedCallsRunning(t *testing.T) {
	t.Parallel()
	f, machine := branchGroupChat(t)
	require.NoError(t, os.RemoveAll(f.primaryDir))
	executor := &daemonLikeExecutor{ensure: diskEnsure("")}

	results := f.runAs(t, machine, executor, f.chat,
		toolCall(tools.ToolWrite, `{"file_path":"a.go","content":"x","project":"Test Project"}`),
		toolCall(tools.ToolView, `{"file_path":"a.go","project":"api"}`))
	assert.True(t, results[0].IsError)
	assert.Contains(t, results[0].Content, "Nothing ran: the project's folder, "+f.primaryDir)
	assert.False(t, results[1].IsError, results[1].Content)
	require.Len(t, executor.requests, 1)
	assert.Equal(t, f.apiDir, executor.requests[0].WorktreePath)
}

// unlinkedEnsure answers worktree.ensure as a machine does whose workspace at
// path lost its git repository; every other folder is there.
func unlinkedEnsure(path string) func(toolexec.WorkspaceEnsureRequest) (*toolexec.WorkspaceEnsureResponse, error) {
	return func(req toolexec.WorkspaceEnsureRequest) (*toolexec.WorkspaceEnsureResponse, error) {
		if req.Path == path {
			return &toolexec.WorkspaceEnsureResponse{Status: toolexec.WorkspaceUnlinked, Path: path, Detail: "the project's repository /new/shop has no record of it"}, nil
		}
		return &toolexec.WorkspaceEnsureResponse{Status: toolexec.WorkspacePresent, Path: req.Path}, nil
	}
}

// The project's folder was moved and the workspace could not be linked to it:
// git would fail in every call, so none runs there, nor in the main checkout.
func TestExecuteTools_NothingRunsInAWorkspaceThatLostItsRepository(t *testing.T) {
	t.Parallel()
	f := setupWorkspaceRecoveryFixture(t)
	t.Cleanup(f.h.Cleanup)
	executor := &daemonLikeExecutor{ensure: unlinkedEnsure(f.workspace)}

	out := f.run(t, executor, bashCall("git status"), writeCall())
	require.Len(t, out.ToolResults, 2)
	for _, result := range out.ToolResults {
		assert.True(t, result.GetIsError())
		text := result.GetContent()
		for _, want := range []string{"Nothing ran", f.workspace, "test-branch", "machine daemon-o", "/new/shop has no record of it", useFolderLabel, moveToMainMenuLabel} {
			assert.Contains(t, text, want)
		}
		assert.NotContains(t, text, "wait_for_machine", "waiting does not bring the repository back")
		assert.NotContains(t, text, "does not exist on", "the workspace's files are there")
	}
	assert.Empty(t, executor.requests)

	executor.ensure = nil // linked again
	out = f.run(t, executor, bashCall("git status"))
	require.False(t, out.ToolResults[0].GetIsError(), out.ToolResults[0].GetContent())
	assert.Equal(t, f.workspace, executor.requests[0].WorktreePath)
}

// An attached project's workspace that lost its repository refuses that
// project's calls alone, and stays the chat's workspace of it.
func TestChatBranches_AnAttachedWorkspaceThatLostItsRepositoryIsRefusedAlone(t *testing.T) {
	t.Parallel()
	f, machine := branchGroupChat(t)
	wt := f.worktreeOf(t, f.api.ID, "feature", "feat/x", t.TempDir())
	_, err := store.BindChatBranch(context.Background(), f.h.Repo().ORM(), f.chat, f.api.ID, wt.ID, "")
	require.NoError(t, err)
	executor := &daemonLikeExecutor{ensure: unlinkedEnsure(wt.Path)}

	results := f.runAs(t, machine, executor, f.chat,
		toolCall(tools.ToolView, `{"file_path":"a.go","project":"api"}`),
		toolCall(tools.ToolView, `{"file_path":"a.go","project":"Test Project"}`))
	assert.True(t, results[0].IsError)
	assert.Contains(t, results[0].Content, "Nothing ran: the workspace \"feature\", "+wt.Path)
	assert.Contains(t, results[0].Content, "has no record of it")
	assert.NotContains(t, results[0].Content, moveToMainMenuLabel, "the chat's menu moves its own workspace only")
	assert.False(t, results[1].IsError, results[1].Content)
	require.Len(t, executor.requests, 1)
	assert.Equal(t, f.primaryDir, executor.requests[0].WorktreePath)
	assert.Equal(t, wt.ID, f.attachedBinding(t, f.api.ID), "the binding is kept")
}

func TestRanNowhere(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		status, path, main string
		want               bool
	}{
		"no folder":                     {toolexec.WorkspaceFallback, "", "/p/shop", true},
		"home directory":                {toolexec.WorkspaceFallback, "/home/u", "/p/shop", true},
		"no main checkout on record":    {toolexec.WorkspaceFallback, "/home/u", "", true},
		"the main checkout":             {toolexec.WorkspaceFallback, "/p/shop", "/p/shop", false},
		"a Windows daemon's spelling":   {toolexec.WorkspaceFallback, `C:\src\shop`, "C:/src/shop", false},
		"a Windows home directory":      {toolexec.WorkspaceFallback, `C:\Users\u`, "C:/src/shop", true},
		"a macOS folder with colons":    {toolexec.WorkspaceFallback, "/Users/u/shop: v2", "/Users/u/shop: v2/", false},
		"home of a folder with a colon": {toolexec.WorkspaceFallback, "/Users/u", "/Users/u/shop: v2", true},
		"present":                       {toolexec.WorkspacePresent, "/p/shop", "/p/main", false},
	} {
		assert.Equal(t, tc.want, ranNowhere(&toolexec.WorkspaceEnsureResponse{Status: tc.status, Path: tc.path}, tc.main), name)
	}
	assert.False(t, ranNowhere(nil, "/p/shop"))
}

// Only the ways out that fit the case are offered.
func TestMissingFolderRefusal_OffersOnlyWhatFits(t *testing.T) {
	t.Parallel()
	clone := `clone the project again with the "Clone it onto …" button in the Files tab`
	move := `choose "Move to main checkout" in the chat's menu, then ` + clone
	putBack := `put /p/shop back on "box"`

	main := missingFolder{path: "/p/shop", main: "/p/shop", machine: `"box"`, cloneable: true}
	text := missingFolderRefusal(main)
	assert.Contains(t, text, putBack)
	assert.Contains(t, text, clone)
	assert.NotContains(t, text, "Move to main checkout")
	assert.NotContains(t, text, "new chat")

	branch := missingFolder{path: "/w/feat", branch: "feat/x", reason: "the repository is missing.", main: "/p/shop", machine: `"box"`, cloneable: true}
	text = missingFolderRefusal(branch)
	assert.Contains(t, text, "/w/feat (branch `feat/x`)")
	assert.Contains(t, text, "neither does the project's main checkout, /p/shop")
	assert.Contains(t, text, "could not be recreated: the repository is missing. The user can")
	assert.Contains(t, text, move)

	plain := missingFolder{path: "/p/shop", main: "/p/shop", machine: `"box"`, elsewhere: []string{`"laptop"`}}
	text = missingFolderRefusal(plain)
	assert.Contains(t, text, putBack)
	assert.Contains(t, text, `start a new chat on "laptop", recorded as having the project`)
	assert.NotContains(t, text, "lone the project", "nothing to clone from")

	for _, m := range []missingFolder{main, branch, plain} {
		text := missingFolderRefusal(m)
		assert.Contains(t, text, "Nothing ran")
		assert.NotContains(t, text, "GitHub", "whether an account is connected is not known here")
		assert.NotContains(t, text, "lost", "the machine only knows that the folder is not there")
		assert.NotContains(t, text, "deleted")
	}
}

// The refusal sends people to buttons by name: these are the web app's names.
func TestMissingFolderRefusal_NamesTheWebAppsLabels(t *testing.T) {
	t.Parallel()
	for file, label := range map[string]string{
		"FileBrowser/ProjectCheckoutMissingPanel.tsx": "`" + cloneOntoLabel + " ${machine}`",
		"FileBrowser/RightSidebar.tsx":                `label: "` + filesTabLabel + `"`,
		"Settings/projects/ProjectMachines.tsx":       ">" + useFolderLabel + "</button>",
		"Chat/WorkspaceRecoveryMenuItems.tsx":         moveToMainMenuLabel + "\n      </button>",
	} {
		source, err := os.ReadFile(filepath.Join("../../../../../frontends/web/src/components", file))
		require.NoError(t, err)
		assert.Contains(t, string(source), label, file)
	}
}

// Which machines and ways out a refusal names comes from the records.
func TestDescribeMissingFolder_ReadsTheProjectsRecords(t *testing.T) {
	t.Parallel()
	f := newChatCheckoutFixture(t)
	ctx := context.Background()
	reads := rowreads.Of(f.h.Repo())
	a := NewExecuteToolsActivity(rowreads.WithRepo(f.h.Repo()), workspaceRowsOf(f.h.Repo()), toolCallsOf(f.h.Repo()), &daemonLikeExecutor{})
	remote := "https://github.com/acme/shop.git"
	project := &db.Project{ID: uuid.NewString(), UserID: f.user, Name: "shop", Path: "/p/shop", RemoteURL: &remote}
	require.NoError(t, reads.CreateProject(ctx, project))
	for _, name := range []string{"box", "laptop", "empty"} {
		id := name + "-" + f.user
		_, err := store.UpsertDaemonIdentity(ctx, f.h.Repo().ORM(), core.DaemonIdentity{DaemonID: id, UserID: f.user, Name: name}, time.Now(), time.Now())
		require.NoError(t, err)
		if name != "empty" {
			require.NoError(t, reads.UpsertProjectDaemon(ctx, project.ID, id, "/p/shop", nil))
		}
	}

	m := a.describeMissingFolder(ctx, project, "box-"+f.user, "/p/shop", "/p/shop")
	assert.Equal(t, `"box"`, m.machine)
	assert.Equal(t, []string{`"laptop"`}, m.elsewhere)
	assert.True(t, m.cloneable)
	project.RemoteURL = nil
	assert.False(t, a.describeMissingFolder(ctx, project, "box-"+f.user, "/p/shop", "/p/shop").cloneable)
}
