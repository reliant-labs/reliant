// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/projectcheckout"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// A CHAT OF ATTACHMENTS REACHES ITS ATTACHED PROJECTS' WORKTREES.
//
// The worktree tool and spawn work in every project of a chat with several,
// not in a group chat's alone: a worktree of an attached project is made with
// the worktree tool's `project`, and a sub-agent spawned into it works there.
// Unlike a group chat's, nothing is bound to the chat.

// The worktree tool's `project` sends the call to that project's checkout, so
// the worktree is the attached project's; the chat binds nothing.
func TestWorktreeTool_AChatOfAttachmentsActsOnTheProjectItNames(t *testing.T) {
	t.Parallel()
	f := newMultiProjectChat(t)
	ctx := context.Background()
	require.NoError(t, rowreads.Of(f.h.Repo()).CreateRepo(ctx, &core.Repo{ID: uuid.NewString(), ProjectID: f.api.ID, Name: "api"}))

	result, _, req := f.call(t, tools.ToolWorktree, `{"action":"create","name":"feature","project":"api"}`)
	require.False(t, result.GetIsError(), result.GetContent())
	require.NotNil(t, req)
	assert.Equal(t, f.api.ID, req.ProjectID, "the attached project's worktrees")
	assert.Equal(t, f.apiDir, req.ProjectPath, "its checkout on the chat's machine")
	assert.JSONEq(t, `{"action":"create","name":"feature"}`, req.ToolInput, "project never reaches the tool")
	require.Len(t, req.Repos, 1)
	assert.Equal(t, "api", req.Repos[0].Name)
	assert.Empty(t, f.attachedBinding(t, f.api.ID), "a chat of attachments binds no branch workspace")
	assert.NotContains(t, result.GetContent(), "branch workspace")

	result, _, req = f.call(t, tools.ToolWorktree, `{"action":"list"}`)
	require.False(t, result.GetIsError(), result.GetContent())
	require.NotNil(t, req)
	assert.Equal(t, f.project, req.ProjectID, "without project: the primary's, as before")

	result, _, req = f.call(t, tools.ToolWorktree, `{"action":"list","project":"forge"}`)
	assert.Nil(t, req, "nothing ran")
	assert.True(t, result.GetIsError())
	assert.Contains(t, result.GetContent(), `"forge" is not one of this chat's projects`)
	assert.Contains(t, result.GetContent(), "attach that project to this chat")
}

// spawn(worktree: …) in a chat of attachments finds an attached project's
// worktree; an unqualified name the primary has stays the primary's, as it
// was, and either qualifier picks another project's.
func TestSpawnWorktree_AChatOfAttachmentsResolvesAcrossItsProjects(t *testing.T) {
	t.Parallel()
	f := newMultiProjectChat(t)
	primaryShared := f.worktreeOf(t, f.project, "shared", "feat/s", t.TempDir())
	apiShared := f.worktreeOf(t, f.api.ID, "shared", "feat/s", t.TempDir())
	apiOnly := f.worktreeOf(t, f.api.ID, "only-api", "feat/o", t.TempDir())
	other := f.attach(t, "docs", "cloud-box", t.TempDir())
	docsShared := f.worktreeOf(t, other.ID, "docs-api", "feat/d", t.TempDir())
	f.worktreeOf(t, f.api.ID, "docs-api", "feat/d", t.TempDir())

	out := f.spawnIn(t, "only-api", "")
	require.Empty(t, out.Refusal)
	assert.Equal(t, apiOnly.ID, f.threadWorktree(t, out.ThreadID), "an attached project's worktree")

	out = f.spawnIn(t, "shared", "")
	require.Empty(t, out.Refusal)
	assert.Equal(t, primaryShared.ID, f.threadWorktree(t, out.ThreadID), "the primary's wins, as before attachments were looked in")

	out = f.spawnIn(t, "shared", "api")
	require.Empty(t, out.Refusal)
	assert.Equal(t, apiShared.ID, f.threadWorktree(t, out.ThreadID))

	out = f.spawnIn(t, "api/shared", "")
	require.Empty(t, out.Refusal)
	assert.Equal(t, apiShared.ID, f.threadWorktree(t, out.ThreadID))

	out = f.spawnIn(t, apiOnly.ID, "")
	require.Empty(t, out.Refusal, "by id too")
	assert.Equal(t, apiOnly.ID, f.threadWorktree(t, out.ThreadID))

	out = f.spawnIn(t, "docs-api", "")
	assert.Contains(t, out.Refusal, "more than one of this chat's projects has an active worktree of that name", "two attachments share it")
	out = f.spawnIn(t, "docs-api", "docs")
	require.Empty(t, out.Refusal)
	assert.Equal(t, docsShared.ID, f.threadWorktree(t, out.ThreadID))

	out = f.spawnIn(t, "shared", "forge")
	assert.Contains(t, out.Refusal, `"forge" is not one of this chat's projects`)
	assert.Contains(t, out.Refusal, "attach it to this chat")
}

// A sub-agent spawned into an attached project's worktree of a chat of
// attachments works there: a call without `project` runs in its worktree,
// as that project's, and one naming the primary in the primary's checkout.
func TestChatOfAttachments_ASubAgentInAnAttachedProjectsWorktreeRunsThere(t *testing.T) {
	t.Parallel()
	f := newMultiProjectChat(t)
	machine := &branchMachine{groupFolderRouter: &groupFolderRouter{folder: t.TempDir()}, t: t}
	apiDir := t.TempDir()
	apiWT := f.worktreeOf(t, f.api.ID, "only-api", "feat/o", apiDir)
	out := f.spawnIn(t, "only-api", "api")
	require.Empty(t, out.Refusal)

	executor := &daemonLikeExecutor{}
	results := f.runAs(t, machine, executor, out.ThreadID, toolCall(tools.ShellToolName, `{"command":"ls"}`))
	require.False(t, results[0].IsError, results[0].Content)
	require.Len(t, executor.requests, 1)
	assert.Equal(t, apiDir, executor.requests[0].WorktreePath, "its own worktree")
	assert.Equal(t, f.api.ID, executor.requests[0].ProjectID, "as the attached project's")
	assert.Equal(t, apiWT.ID, executor.requests[0].WorktreeID)

	executor = &daemonLikeExecutor{}
	results = f.runAs(t, machine, executor, out.ThreadID, toolCall(tools.ShellToolName, `{"command":"ls","project":"Test Project"}`))
	require.False(t, results[0].IsError, results[0].Content)
	require.Len(t, executor.requests, 1)
	assert.Equal(t, f.primaryDir, executor.requests[0].WorktreePath, "the primary's main checkout")
	assert.Equal(t, f.project, executor.requests[0].ProjectID)
}

// A chat of attachments is told how to work on another project's branch, and
// a sub-agent at home in an attached project which project it works in.
func TestChatProjectsNote_AChatOfAttachmentsAndItsWorktrees(t *testing.T) {
	t.Parallel()
	f := newMultiProjectChat(t)
	act := &CallLLMActivity{repo: catalogpintest.Repo(t, f.h.Repo())}
	projects := func() []chatProject {
		return []chatProject{
			{project: &db.Project{ID: "p", Name: "app"}, primary: true, home: true, value: "app"},
			{project: &db.Project{ID: "q", Name: "api"}, value: "api"},
		}
	}
	checkouts := []callCheckout{{main: projectcheckout.Target{Path: "/srv/app"}}, {main: projectcheckout.Target{Path: "/srv/api"}}}

	note := act.chatProjectsNote(context.Background(), projects(), checkouts, nil, notGroupChat, true)
	assert.Contains(t, note, "omit it for the primary project, which your working directory above belongs to")
	assert.Contains(t, note, "create a worktree of it with the worktree tool (action create, with `project`)")
	assert.Contains(t, note, "spawn(worktree=<name>, project=<project>)")
	assert.NotContains(t, act.chatProjectsNote(context.Background(), projects(), checkouts, nil, notGroupChat, false), "worktree tool", "only where it can be loaded")

	homed := act.chatProjectsNote(context.Background(), homedAt(projects(), "q"), checkouts, nil, notGroupChat, true)
	assert.Contains(t, homed, "your working directory above is a workspace of the project api, where you were sent to work")
	assert.Contains(t, homed, "omit it for api, whose calls run in this workspace")
	assert.Contains(t, homed, "\n- app (the primary): /srv/app")
}
