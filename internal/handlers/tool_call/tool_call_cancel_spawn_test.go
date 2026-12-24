// Copyright (c) 2025 Reliant Labs
package tool_call

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/signaltest"
	"github.com/reliant-labs/reliant/internal/toolexec/toolexectest"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// seedCancellableSpawn creates a spawn tool call whose child workflow is
// running — the state a user is in when they click cancel on a spawn card.
func seedCancellableSpawn(
	t *testing.T,
	repo *db.TestDB,
	ctx context.Context,
	childStatus core.WorkflowStatus,
) (toolCallID, childWorkflowID string) {
	t.Helper()
	now := time.Now().UTC()

	chatID := uuid.New().String()
	threadID := chatID
	cwID := uuid.New().String()
	messageID := uuid.New().String()
	toolCallID = "toolu_" + uuid.New().String()[:8]
	childWorkflowID = uuid.New().String()

	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
		ID: chatID, Title: "cancel spawn", ProjectID: "test-project", UserID: "test-user",
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	_, err := rowreads.Of(repo).CreateThread(ctx, &db.Thread{ID: threadID, ChatID: chatID, CreatedAt: now})
	require.NoError(t, err)
	_, err = store.InsertContextWindow(ctx, repo.ORM(), &db.ContextWindow{ID: cwID, ThreadID: threadID, Sequence: 0, CreatedAt: now})
	require.NoError(t, err)
	require.NoError(t, messagewrite.Over(repo).CreateMessage(ctx, &db.Message{
		ID: messageID, ChatID: chatID, Ordinal: 1, Seq: 1, ThreadID: threadID,
		ContextWindowID: cwID, Role: reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT,
		CreatedAt: now, UpdatedAt: now,
	}))
	require.NoError(t, messagewrite.Over(repo).CreateContentBlock(ctx, &db.MessageContentBlock{
		ID: uuid.New().String(), MessageID: messageID, Position: 0,
		BlockType:  reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_CALL,
		ToolCallID: &toolCallID,
		ToolName:   ptr.Of("spawn"),
		Version:    ptr.Of(1),
		CreatedAt:  now, UpdatedAt: now,
	}))

	// The child workflow doing the actual work.
	require.NoError(t, rowreads.WorkflowsOf(repo).CreateWorkflow(ctx, &db.Workflow{
		ID: childWorkflowID, ChatID: chatID, WorkflowName: "builtin://agent",
		Thread: childWorkflowID, Status: childStatus, CreatedAt: now,
	}))

	// The durable row linking the call to that workflow.
	require.NoError(t, store.UpsertToolCall(ctx, repo.ORM(), &db.ToolCall{
		ID: toolCallID, ChatID: chatID, MessageID: &messageID, ThreadID: &threadID,
		ToolName: "spawn", Status: core.ToolCallStatusExecuting,
		ChildWorkflowID: &childWorkflowID,
		RequestedAt:     now, CreatedAt: now, UpdatedAt: now,
	}))

	return toolCallID, childWorkflowID
}

// Cancelling a spawn must SIGNAL THE PARENT workflow.
//
// A spawn is not a Temporal execution of its own — executeSpawnInline runs it
// as a goroutine inside the parent — so there is nothing to terminate. The
// previous version of this fix called TerminateWorkflow(child_workflow_id) and
// failed every time with "workflow not found for ID", because that id names a
// thread and a DB row. The failure was best-effort, so the tool call was still
// marked cancelled: the UI said "cancelled" while the spawn wrote another
// twelve messages over the following seventeen minutes.
func TestCancelToolCall_SignalsParentToCancelSpawn(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")

	toolCallID, childThreadID := seedCancellableSpawn(t, repo, ctx, core.Active())

	tc := &signaltest.Recorder{}
	svc := NewTestToolCall(t, WithToolCallDeps(Deps{Repo: rowreads.WithRepo(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Chats: store.NewChatExtStore(repo.ORM()), Temporal: tc, Router: &toolexectest.Recorder{}}))

	resp, err := svc.CancelToolCall(ctx, connect.NewRequest(&reliantv1.CancelToolCallRequest{
		ToolCallId: toolCallID,
	}))
	require.NoError(t, err)
	require.True(t, resp.Msg.Success)

	require.Len(t, tc.Signals, 1, "cancelling a spawn must reach the parent that is running it")
	require.Equal(t, v2.CancelThreadSignalName, tc.Signals[0].Name)

	sig, ok := tc.Signals[0].Arg.(v2.CancelThreadSignal)
	require.True(t, ok, "signal payload must be a CancelThreadSignal")
	require.Equal(t, childThreadID, sig.Thread)
	require.Equal(t, toolCallID, sig.ToolCallID,
		"the tool call id is the only handle the UI has; the spawn is addressed by both")
}

// If the signal cannot be delivered the spawn is still running, so the RPC must
// fail rather than report a cancellation that did not happen.
func TestCancelToolCall_SignalFails_DoesNotClaimCancelled(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")

	toolCallID, childThreadID := seedCancellableSpawn(t, repo, ctx, core.Active())

	tc := &signaltest.Recorder{SignalErr: errors.New("workflow not found")}
	svc := NewTestToolCall(t, WithToolCallDeps(Deps{Repo: rowreads.WithRepo(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Chats: store.NewChatExtStore(repo.ORM()), Temporal: tc, Router: &toolexectest.Recorder{}}))

	_, err := svc.CancelToolCall(ctx, connect.NewRequest(&reliantv1.CancelToolCallRequest{
		ToolCallId: toolCallID,
	}))
	require.Error(t, err)
	require.Equal(t, connect.CodeUnavailable, svcerr.Code(err))

	wf, wfErr := store.LoadWorkflow(ctx, repo.ORM(), childThreadID)
	require.NoError(t, wfErr)
	require.Equal(t, core.Active(), wf.Status,
		"a spawn that is still running must not be recorded as cancelled")
}

// Once the signal is delivered, the spawn's DB row is reconciled to CANCELLED
// so a reload agrees with what the user asked for.
func TestCancelToolCall_ReconcilesSpawnWorkflowRow(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")

	toolCallID, childThreadID := seedCancellableSpawn(t, repo, ctx, core.Active())

	svc := NewTestToolCall(t, WithToolCallDeps(Deps{Repo: rowreads.WithRepo(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Chats: store.NewChatExtStore(repo.ORM()), Temporal: &signaltest.Recorder{}, Router: &toolexectest.Recorder{}}))
	_, err := svc.CancelToolCall(ctx, connect.NewRequest(&reliantv1.CancelToolCallRequest{
		ToolCallId: toolCallID,
	}))
	require.NoError(t, err)

	wf, err := store.LoadWorkflow(ctx, repo.ORM(), childThreadID)
	require.NoError(t, err)
	require.Equal(t, core.Cancelled(), wf.Status)
}

// A non-spawn tool call has no child workflow, and cancelling it must not
// reach for one. This pins the blast radius: cancel stays scoped to the one
// tool, which is why it was narrowed away from cancelling the chat workflow in
// the first place.
func TestCancelToolCall_RegularToolTouchesNoWorkflow(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
	now := time.Now().UTC()

	chatID := uuid.New().String()
	threadID := chatID
	cwID := uuid.New().String()
	messageID := uuid.New().String()
	toolCallID := "toolu_" + uuid.New().String()[:8]
	chatWorkflowID := uuid.New().String()

	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
		ID: chatID, Title: "regular tool", ProjectID: "test-project", UserID: "test-user",
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	_, err := rowreads.Of(repo).CreateThread(ctx, &db.Thread{ID: threadID, ChatID: chatID, CreatedAt: now})
	require.NoError(t, err)
	_, err = store.InsertContextWindow(ctx, repo.ORM(), &db.ContextWindow{ID: cwID, ThreadID: threadID, Sequence: 0, CreatedAt: now})
	require.NoError(t, err)
	require.NoError(t, messagewrite.Over(repo).CreateMessage(ctx, &db.Message{
		ID: messageID, ChatID: chatID, Ordinal: 1, Seq: 1, ThreadID: threadID,
		ContextWindowID: cwID, Role: reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT,
		CreatedAt: now, UpdatedAt: now,
	}))
	require.NoError(t, messagewrite.Over(repo).CreateContentBlock(ctx, &db.MessageContentBlock{
		ID: uuid.New().String(), MessageID: messageID, Position: 0,
		BlockType:  reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_CALL,
		ToolCallID: &toolCallID,
		ToolName:   ptr.Of("bash"),
		Version:    ptr.Of(1),
		CreatedAt:  now, UpdatedAt: now,
	}))
	require.NoError(t, store.UpsertToolCall(ctx, repo.ORM(), &db.ToolCall{
		ID: toolCallID, ChatID: chatID, MessageID: &messageID, ThreadID: &threadID,
		ToolName: "bash", Status: core.ToolCallStatusExecuting,
		RequestedAt: now, CreatedAt: now, UpdatedAt: now,
	}))
	// The chat's own workflow, which a tool cancel must never touch.
	require.NoError(t, rowreads.WorkflowsOf(repo).CreateWorkflow(ctx, &db.Workflow{
		ID: chatWorkflowID, ChatID: chatID, WorkflowName: "builtin://agent",
		Thread: threadID, Status: core.Active(), CreatedAt: now,
	}))

	svc := NewTestToolCall(t, WithToolCallDeps(Deps{Repo: rowreads.WithRepo(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Chats: store.NewChatExtStore(repo.ORM()), Router: &toolexectest.Recorder{}}))
	_, err = svc.CancelToolCall(ctx, connect.NewRequest(&reliantv1.CancelToolCallRequest{
		ToolCallId: toolCallID,
	}))
	require.NoError(t, err)

	wf, err := store.LoadWorkflow(ctx, repo.ORM(), chatWorkflowID)
	require.NoError(t, err)
	require.Equal(t, core.Active(), wf.Status,
		"cancelling one tool must not stop the chat, nor its siblings")
}

// A RESUMED spawn's tool call names a workflow row that is NOT the child's
// thread: the thread is the original one being resumed, while child_workflow_id
// is derived from the new tool call. The UI path used to pass child_workflow_id
// as the signal's "thread", which only worked because the runtime also matches
// the tool call id. The thread must come from the workflow row's own `thread`
// column, and the reconcile must still CAS the workflow row.
func TestCancelToolCall_ResumedSpawn_SignalsOriginalThreadAndReconcilesWorkflowRow(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")

	toolCallID, resumedWorkflowID := seedCancellableSpawn(t, repo, ctx, core.Active())
	wf, err := store.LoadWorkflow(ctx, repo.ORM(), resumedWorkflowID)
	require.NoError(t, err)

	// The pre-existing thread being resumed, and a fresh workflow row — derived
	// from the new tool call — that executes it. seedCancellableSpawn made the
	// first-spawn shape (thread == workflow id); build the resumption by hand.
	originalThreadID := uuid.New().String()
	_, err = rowreads.Of(repo).CreateThread(ctx, &db.Thread{ID: originalThreadID, ChatID: wf.ChatID, CreatedAt: time.Now().UTC()})
	require.NoError(t, err)

	liveWorkflowID := "wf-resume-" + uuid.New().String()[:8]
	resumeToolCallID := "toolu_resume_" + uuid.New().String()[:8]
	now := time.Now().UTC()
	require.NoError(t, rowreads.WorkflowsOf(repo).CreateWorkflow(ctx, &db.Workflow{
		ID: liveWorkflowID, ChatID: wf.ChatID, WorkflowName: "builtin://agent",
		Thread: originalThreadID, Status: core.Active(), CreatedAt: now,
	}))
	require.NoError(t, store.UpsertToolCall(ctx, repo.ORM(), &db.ToolCall{
		ID: resumeToolCallID, ChatID: wf.ChatID, ThreadID: &wf.ChatID,
		ToolName: "spawn", Status: core.ToolCallStatusExecuting,
		ChildWorkflowID: &liveWorkflowID,
		RequestedAt:     now, CreatedAt: now, UpdatedAt: now,
	}))
	require.NotEqual(t, liveWorkflowID, originalThreadID)

	// Cancel by the resumption's call. It has no content block, so go through
	// the helper directly rather than the RPC, which resolves chat via a block.
	tc := &signaltest.Recorder{}
	svc := NewTestToolCall(t, WithToolCallDeps(Deps{Repo: rowreads.WithRepo(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Chats: store.NewChatExtStore(repo.ORM()), Temporal: tc, Router: &toolexectest.Recorder{}}))
	require.NoError(t, svc.cancelChildWorkflowForToolCall(ctx, resumeToolCallID))
	_ = toolCallID

	require.Len(t, tc.Signals, 1)
	sig, ok := tc.Signals[0].Arg.(v2.CancelThreadSignal)
	require.True(t, ok)
	require.Equal(t, originalThreadID, sig.Thread,
		"the signal must name the original thread, read from the workflow row — not child_workflow_id")
	require.Equal(t, resumeToolCallID, sig.ToolCallID)

	after, err := store.LoadWorkflow(ctx, repo.ORM(), liveWorkflowID)
	require.NoError(t, err)
	require.Equal(t, core.Cancelled(), after.Status, "the live workflow row must be the one reconciled")

	original, err := store.LoadWorkflow(ctx, repo.ORM(), resumedWorkflowID)
	require.NoError(t, err)
	require.Equal(t, core.Active(), original.Status, "an unrelated row must be left alone")
}
