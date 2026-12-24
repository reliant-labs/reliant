package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	activitytypes "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// `reliant chat set-machine` (SetChatDaemon) moves a chat while its run lives.
// The run's session selector is the pin as it was at launch, so routing by it
// kept every later turn on the old machine (prod, 2026-11-28: five turns on
// cicd after the move to ovh-build-1). The workspace check and the tool call
// both go to the machine the chat names now.
func TestExecuteTools_LiveRunFollowsTheChatsMachineMove(t *testing.T) {
	t.Parallel()
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx := context.Background()
	user, project, chat := uuid.NewString(), uuid.NewString(), uuid.NewString()
	dir := t.TempDir()
	h.CreateTestProjectWithPath(ctx, project, user, dir)
	h.CreateTestChat(ctx, chat, project, user)
	launchedOn, movedTo := "cicd", "ovh-build-1"
	for _, id := range []string{launchedOn, movedTo} {
		require.NoError(t, rowreads.Of(h.Repo()).UpsertDaemon(ctx, &db.Daemon{ID: id, UserID: user}))
		require.NoError(t, rowreads.Of(h.Repo()).UpsertProjectDaemon(ctx, project, id, dir, nil))
	}
	run := func() (workspace, tool string) {
		t.Helper()
		executor := &daemonLikeExecutor{}
		var output ExecuteToolsOutput
		err := h.ExecuteActivity(NewExecuteToolsActivity(ExecuteToolsDeps{Store: catalogpintest.Repo(t, h.Repo()), Rows: workspaceRowsOf(h.Repo()), ToolCalls: toolCallsOf(h.Repo()), ToolExecutor: executor, Preemption: store.NewAgentMessageExtStore(h.Repo().ORM())}).Execute, ExecuteToolsInput{
			ChatID: chat, Thread: chat, ProjectPath: dir,
			ToolCalls: []message.ToolCall{bashCall("hostname")},
			// The run's session_daemon_id, snapshotted when it launched.
			DaemonSelector: &activitytypes.DaemonSelector{ID: launchedOn, Session: true},
		}, &output)
		require.NoError(t, err)
		require.Len(t, output.ToolResults, 1)
		require.False(t, output.ToolResults[0].GetIsError(), output.ToolResults[0].GetContent())
		require.Len(t, executor.requests, 1)
		require.Len(t, executor.selectors, 1)
		require.NotNil(t, executor.selectors[0])
		require.NotNil(t, executor.requests[0].DaemonSelector)
		return executor.selectors[0].ID, executor.requests[0].DaemonSelector.ID
	}

	require.NoError(t, store.UpdateChatActiveDaemon(ctx, h.Repo().ORM(), chat, &launchedOn))
	workspace, tool := run()
	assert.Equal(t, launchedOn, workspace)
	assert.Equal(t, launchedOn, tool)

	require.NoError(t, store.UpdateChatActiveDaemon(ctx, h.Repo().ORM(), chat, &movedTo))
	workspace, tool = run()
	assert.Equal(t, movedTo, workspace, "the workspace check runs on the chat's machine as it is now")
	assert.Equal(t, movedTo, tool, "the tool call runs on the chat's machine as it is now")
}

// An in-flight run from before launch-time pinning has no session selector.
// The migration (or another send) can pin its chat, but the run's snapshotted
// inputs never change. Registering a CI-only cloud machine must not move its
// workspace check OR its tools to that new, empty disk.
func TestExecuteTools_LiveChatStaysOnMachineWhenSecondCloudRegisters(t *testing.T) {
	t.Parallel()
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx := context.Background()
	user, project, chat := uuid.NewString(), uuid.NewString(), uuid.NewString()
	dir := t.TempDir()
	h.CreateTestProjectWithPath(ctx, project, user, dir)
	h.CreateTestChat(ctx, chat, project, user)
	original := "ws-ws-2aab1465"
	require.NoError(t, store.UpdateChatActiveDaemon(ctx, h.Repo().ORM(), chat, &original))

	register := func(id string, updated time.Time) {
		t.Helper()
		managed := "managed"
		require.NoError(t, rowreads.Of(h.Repo()).UpsertDaemon(ctx, &db.Daemon{ID: id, UserID: user, DaemonType: &managed}))
		// Fix the ordering without a sleep; real registration refreshes updated_at.
		_, err := h.sqlDB.ExecContext(ctx, `UPDATE daemons SET updated_at = $1 WHERE id = $2`, updated, id)
		require.NoError(t, err)
		now := time.Now()
		require.NoError(t, rowreads.Of(h.Repo()).UpsertDaemonAttachment(ctx, &db.DaemonAttachment{
			DaemonID: id, UserID: user, Source: db.DaemonAttachmentSourceInbound,
			AttachedAt: now, LastStreamActivity: now,
		}))
	}
	register(original, time.Now().Add(-time.Minute))
	// The project is checked out on the chat's machine only.
	require.NoError(t, rowreads.Of(h.Repo()).UpsertProjectDaemon(ctx, project, original, dir, nil))
	router := toolexec.NewNATSDaemonRouter(nil, toolexec.WithDatabase(rowreads.Of(h.Repo())))
	executor := &daemonLikeExecutor{}
	run := func() {
		t.Helper()
		executor.requests, executor.selectors = nil, nil
		var output ExecuteToolsOutput
		err := h.ExecuteActivity(NewExecuteToolsActivity(ExecuteToolsDeps{Store: catalogpintest.Repo(t, h.Repo()), Rows: workspaceRowsOf(h.Repo()), ToolCalls: toolCallsOf(h.Repo()), ToolExecutor: executor, Preemption: store.NewAgentMessageExtStore(h.Repo().ORM())}).Execute, ExecuteToolsInput{
			ChatID: chat, Thread: chat, ProjectPath: dir,
			ToolCalls: []message.ToolCall{bashCall("pwd")},
			// Deliberately no DaemonSelector: this is an already-running workflow.
		}, &output)
		require.NoError(t, err)
		require.Len(t, output.ToolResults, 1)
		require.False(t, output.ToolResults[0].GetIsError(), output.ToolResults[0].GetContent())
		require.Len(t, executor.requests, 1)
		require.Len(t, executor.selectors, 1)
		for name, selector := range map[string]*toolexec.DaemonSelector{
			"workspace check": executor.selectors[0],
			"tool dispatch":   executor.requests[0].DaemonSelector,
		} {
			id, err := router.ResolveDaemonIDForSelector(ctx, user, selector)
			require.NoError(t, err)
			assert.Equal(t, original, id, "%s must use the durable chat pin", name)
		}
	}
	run()
	register("ws-ws-e164d47d", time.Now())
	defaultID, err := router.ResolveDaemonIDForSelector(ctx, user, nil)
	require.NoError(t, err)
	require.Equal(t, "ws-ws-e164d47d", defaultID, "prove default resolution now chooses the new cloud machine")
	run()
	stored, err := store.GetChat(ctx, h.Repo().ORM(), chat)
	require.NoError(t, err)
	assert.Equal(t, original, *stored.ActiveDaemonID)
}
