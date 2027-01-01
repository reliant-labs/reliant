// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/nomachine"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// What a run for an end user does with each thing that needs a machine. The
// chat's row is given one first, so what keeps the run off it is the rule where
// the chat is read, not how the row came to be written.

func giveEndUserAndMachine(t *testing.T, repo *db.TestDB, chatID, daemonID string) {
	t.Helper()
	_, err := repo.ORM().Bun().NewRaw(`UPDATE chats SET end_user_id = ?, no_machine = false, active_daemon_id = ? WHERE id = ?`,
		uuid.NewString(), daemonID, chatID).Exec(context.Background())
	require.NoError(t, err)
}

func TestEndUserRun_RunStepRunsNothing(t *testing.T) {
	t.Parallel()
	repo := setupTestRepo(t)
	chatID := createTestChat(t, repo)
	giveEndUserAndMachine(t, repo, chatID, activityDefaultDaemon)
	executor := &mockRunExecutor{}
	activity := NewExecuteRunStepActivity(rowreads.WithRepo(repo), workspaceRowsOf(repo), nil, executor)

	suite := &temporaltest.WorkflowTestSuite{}
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(activity.Execute)
	val, err := env.ExecuteActivity(activity.Execute, ExecuteRunStepInput{
		WorkflowID: "wf-1", ChatID: chatID, StepID: "step-1", Command: "echo hello",
		DaemonSelector: &types.DaemonSelector{ID: activityDefaultDaemon},
	})
	require.NoError(t, err)
	var out ExecuteRunStepOutput
	require.NoError(t, val.Get(&out))
	assert.Equal(t, -1, out.ExitCode)
	assert.Equal(t, nomachine.Refusal("run"), out.Stderr)
	assert.Empty(t, executor.calls, "no command reaches a machine")
}

func TestEndUserRun_CreateWorktreeAndGitPublishAreRefused(t *testing.T) {
	t.Parallel()
	f := newPublishActivityFixture(t)
	giveEndUserAndMachine(t, f.repo, f.chat, activityDefaultDaemon)

	_, err := f.run(t, publishNode("autopilot/issue-12", 0))
	require.ErrorContains(t, err, nomachine.ErrNoMachine.Error())
	assert.Empty(t, f.router.commands())
	assert.Zero(t, f.tok.calls)

	worktrees := newActivityPlacementFixture(t)
	chatID := worktrees.chat(t, "")
	giveEndUserAndMachine(t, worktrees.repo, chatID, activityDefaultDaemon)
	_, err = NewCreateWorktreeActivity(rowreads.WithRepo(worktrees.repo), workspaceRowsOf(worktrees.repo), worktrees.router).
		Execute(context.Background(), ActivityInput{
			Runtime: types.RuntimeContext{ChatID: chatID},
			Node:    &reliantv1.Node{Type: "create_worktree", Args: &reliantv1.Node_CreateWorktree{CreateWorktree: &reliantv1.CreateWorktreeArgs{Name: lit("candidate")}}},
		})
	require.ErrorContains(t, err, nomachine.ErrNoMachine.Error())
	assert.Empty(t, worktrees.router.targets)
}

// fetch runs on the server, so it works; a shell command is refused. Both see a
// context marked as having no machine, which is what leaves save_to no machine
// to write to and binds no MCP server (toolexec).
func TestEndUserRun_ServerToolsRunAndMachineToolsDoNot(t *testing.T) {
	t.Parallel()
	f := setupNoMachineFixture(t, false)
	daemonID := "daemon-1"
	require.NoError(t, store.UpdateChatActiveDaemon(context.Background(), f.h.Repo().ORM(), f.chat.ID, &daemonID))
	giveEndUserAndMachine(t, f.h.Repo(), f.chat.ID, daemonID)
	executor := &contextRecordingExecutor{}
	activity := NewExecuteToolsActivity(ExecuteToolsDeps{Store: rowreads.WithRepo(f.h.Repo()), Rows: workspaceRowsOf(f.h.Repo()), ToolCalls: toolCallsOf(f.h.Repo()), ToolExecutor: executor, Preemption: store.NewAgentMessageExtStore(f.h.Repo().ORM())})

	var output ExecuteToolsOutput
	require.NoError(t, f.h.ExecuteActivity(activity.Execute, ExecuteToolsInput{
		ChatID: f.chat.ID,
		Thread: f.chat.ID,
		ToolCalls: []message.ToolCall{
			{ID: "call-fetch-" + uuid.NewString(), Name: tools.ToolFetch, Input: `{"url":"https://example.com","format":"text"}`},
			{ID: "call-shell-" + uuid.NewString(), Name: tools.ShellToolName, Input: `{"command":"ls"}`},
		},
	}, &output))

	results := output.GetToolResults()
	require.Len(t, results, 2)
	assert.False(t, results[0].GetIsError(), "fetch: %s", results[0].GetContent())
	assert.True(t, results[1].GetIsError())
	assert.Equal(t, nomachine.Refusal(tools.ShellToolName), results[1].GetContent())
	assert.True(t, executor.sawNoMachine.Load())
}

// DeleteWorktree sends to the worktree's own machine and never asks the chat
// where the run runs. The router is told whose work it is by the worker
// (nomachine.WithChat, as machineFence sets it) and refuses.
func TestEndUserRun_DeleteWorktreeIsRefusedByTheRouter(t *testing.T) {
	t.Parallel()
	f := newActivityPlacementFixture(t)
	chatID := f.chat(t, "")
	worktree := f.createWorktree(t, chatID, nil)
	giveEndUserAndMachine(t, f.repo, chatID, activityDefaultDaemon)
	router := toolexec.NewNATSDaemonRouter(nil, toolexec.WithDatabase(rowreads.Of(f.repo)))
	activity := NewDeleteWorktreeActivity(rowreads.WithRepo(f.repo), workspaceRowsOf(f.repo), router)

	_, err := activity.Execute(nomachine.WithChat(context.Background(), chatID), DeleteWorktreeInput{ChatID: chatID, Name: worktree.Name})
	require.ErrorContains(t, err, nomachine.ErrNoMachine.Error())
	kept, err := store.GetWorktree(context.Background(), f.repo.ORM(), worktree.ID)
	require.NoError(t, err)
	assert.Nil(t, kept.DeletedAt)
}
