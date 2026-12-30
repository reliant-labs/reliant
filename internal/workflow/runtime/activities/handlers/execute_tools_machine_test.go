// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec"
	activitytypes "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// rowWhileRunning is a tool executor that reads the call's row at the moment
// the call is sent to its machine: what a stop arriving right then would find.
type rowWhileRunning struct {
	read   func(id string) *core.ToolCall
	result *toolexec.ToolResult
	seen   *core.ToolCall
}

func (e *rowWhileRunning) ExecuteTool(_ context.Context, req *toolexec.ToolRequest) (*toolexec.ToolResult, error) {
	e.seen = e.read(req.ToolCallID)
	if e.result != nil {
		return e.result, nil
	}
	return &toolexec.ToolResult{Success: true, Content: "ok"}, nil
}

func (e *rowWhileRunning) Close() error { return nil }

// A call's row names the machine it runs on before it is sent there. A stop or
// a "move to background" comes from another process, which knows the call only
// by its row: without the machine it went to the user's default one, and the
// command on the chat's own machine ran on.
func TestToolCallRowNamesItsMachineBeforeTheCallIsSent(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	t.Cleanup(h.Cleanup)
	ctx := context.Background()
	repo := h.Repo()

	userID := "user-" + uuid.NewString()
	project := h.CreateTestProject(ctx, "project-"+uuid.NewString(), userID)
	laptop, ciBox := uuid.NewString(), uuid.NewString()
	for id, name := range map[string]string{laptop: "laptop", ciBox: "ci-box"} {
		require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: id, UserID: userID, Hostname: &name}))
		now := time.Now()
		require.NoError(t, rowreads.Of(repo).UpsertDaemonAttachment(ctx, &db.DaemonAttachment{
			DaemonID: id, UserID: userID, Source: db.DaemonAttachmentSourceInbound,
			AttachedAt: now, LastStreamActivity: now,
		}))
		db.HoldProjectOnMachineForTest(t, repo, project.ID, id)
	}
	chat := h.CreateTestChat(ctx, "chat-"+uuid.NewString(), project.ID, userID)
	_, err := rowreads.WithRepo(repo).PinChatDaemonIfUnset(ctx, chat.ID, laptop)
	require.NoError(t, err)
	h.CreateTestUserMessage(ctx, chat.ID, chat.ID)

	row := func(id string) *core.ToolCall {
		call, err := rowreads.Of(repo).GetToolCall(ctx, id)
		require.NoError(t, err)
		return call
	}
	run := func(callID, tool, input string, selector *activitytypes.DaemonSelector, result *toolexec.ToolResult) *core.ToolCall {
		t.Helper()
		executor := &rowWhileRunning{read: row, result: result}
		router := toolexec.NewNATSDaemonRouter(nil, toolexec.WithDatabase(rowreads.Of(repo)))
		activity := NewExecuteToolsActivity(ExecuteToolsDeps{Store: rowreads.WithRepo(repo), Rows: workspaceRowsOf(repo), ToolCalls: toolCallsOf(repo), ToolExecutor: executor, Preemption: store.NewAgentMessageExtStore(repo.ORM())}).WithDaemonRouter(router)
		var output ExecuteToolsOutput
		require.NoError(t, h.ExecuteActivity(activity.Execute, ExecuteToolsInput{
			ChatID: chat.ID, Thread: chat.ID, DaemonSelector: selector,
			ToolCalls: []message.ToolCall{{ID: callID, Name: tool, Input: input}},
		}, &output))
		require.NotNil(t, executor.seen, "the call was never sent: %v", output.GetToolResults())
		return executor.seen
	}
	const shell = `{"command":"sleep 600"}`

	assert.Equal(t, laptop, ptrValue(run("call-"+uuid.NewString(), "shell", shell, nil, nil).DaemonID), "the chat's machine")
	assert.Equal(t, ciBox, ptrValue(run("call-"+uuid.NewString(), "shell", shell, &activitytypes.DaemonSelector{ID: ciBox}, nil).DaemonID), "a step's machine by id")
	assert.Equal(t, ciBox, ptrValue(run("call-"+uuid.NewString(), "shell", shell, &activitytypes.DaemonSelector{Name: "ci-box"}, nil).DaemonID), "a step's machine by name")

	// The same call dispatched again on another machine: the row names the one
	// it runs on now, not the first.
	again, now := "call-"+uuid.NewString(), time.Now().UTC()
	require.NoError(t, store.UpsertToolCall(ctx, repo.ORM(), &core.ToolCall{
		ID: again, ChatID: chat.ID, ThreadID: &chat.ID, ToolName: "shell", Status: core.ToolCallStatusExecuting,
		DaemonID: &laptop, RequestedAt: now, StartedAt: &now, CreatedAt: now, UpdatedAt: now,
	}))
	assert.Equal(t, ciBox, ptrValue(run(again, "shell", shell, &activitytypes.DaemonSelector{ID: ciBox}, nil).DaemonID), "a second dispatch on another machine")

	// The machine that answered wins over the one the worker chose, and a
	// later status write keeps it.
	moved := "call-" + uuid.NewString()
	chosen := run(moved, "shell", shell, nil, &toolexec.ToolResult{
		Success: true, Backgrounded: true, DaemonID: ciBox,
		Content: `{"process_id":"proc-1","backgrounded":true}`, Metadata: `{"process_id":"proc-1"}`,
	})
	assert.Equal(t, laptop, ptrValue(chosen.DaemonID), "chosen by the worker")
	assert.Equal(t, ciBox, ptrValue(row(moved).DaemonID), "stamped by the machine that answered")
	done := time.Now().UTC()
	require.NoError(t, db.UpsertToolCallStatus(ctx, rowreads.WithRepo(repo), &core.ToolCall{
		ID: moved, ChatID: chat.ID, ToolName: "shell", Status: core.ToolCallStatusCompleted, CompletedAt: &done, UpdatedAt: done,
	}))
	assert.Equal(t, ciBox, ptrValue(row(moved).DaemonID), "after a later status write")
}
