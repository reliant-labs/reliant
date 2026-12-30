// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/rowreads"

	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/store"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// seedSpawnRelationship creates a parent thread, a child thread it spawned
// (with a matching tool_calls row and a workflows row), and returns their
// ids. childThreadStatus controls whether the child looks alive or finished.
func seedSpawnRelationship(
	t *testing.T,
	repo *db.TestDB,
	ctx context.Context,
	chatID string,
	childThreadStatus db.ThreadStatus,
) (parentThreadID, childThreadID, toolCallID string) {
	t.Helper()
	now := time.Now()

	parentThreadID = uuid.New().String()
	_, err := rowreads.Of(repo).CreateThread(ctx, &db.Thread{
		ID: parentThreadID, ChatID: chatID, Origin: db.ThreadOriginMain,
		Status: db.ThreadStatusRunning, CreatedAt: now,
	})
	require.NoError(t, err)

	childThreadID = uuid.New().String()
	_, err = rowreads.Of(repo).CreateThread(ctx, &db.Thread{
		ID: childThreadID, ChatID: chatID, ParentThreadID: &parentThreadID,
		Origin: db.ThreadOriginSpawn, Status: childThreadStatus, CreatedAt: now,
	})
	require.NoError(t, err)

	childWorkflowID := childThreadID
	wfStatus := db.Active()
	switch childThreadStatus {
	case db.ThreadStatusCompleted:
		wfStatus = db.Completed()
	case db.ThreadStatusFailed:
		wfStatus = db.Failed()
	case db.ThreadStatusCancelled:
		wfStatus = db.Cancelled()
	}
	require.NoError(t, rowreads.WorkflowsOf(repo).CreateWorkflow(ctx, &db.Workflow{
		ID: childWorkflowID, ChatID: chatID, WorkflowName: "builtin://agent",
		Thread: childThreadID, Status: wfStatus, CreatedAt: now,
	}))

	toolCallID = "toolu_" + uuid.New().String()
	require.NoError(t, store.UpsertToolCall(ctx, repo.ORM(), &db.ToolCall{
		ID: toolCallID, ChatID: chatID, ThreadID: &parentThreadID,
		ToolName: "spawn", Status: core.ToolCallStatusExecuting,
		ChildWorkflowID: &childWorkflowID,
		RequestedAt:     now, CreatedAt: now, UpdatedAt: now,
	}))

	return parentThreadID, childThreadID, toolCallID
}

func runSpawnSend(t *testing.T, tool Tool, rc *rctx.ToolContext, params SpawnSendParams) ToolResponse {
	t.Helper()
	inputJSON, err := json.Marshal(params)
	require.NoError(t, err)
	resp, err := tool.Run(rc, ToolCall{ID: "test-call", Name: SpawnSendToolName, Input: string(inputJSON)})
	require.NoError(t, err)
	return resp
}

func TestSpawnSend_ToRunningChild_QueuesHonestReceipt(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	chatID := uuid.New().String()
	createTestChat(t, repo, chatID)

	parentID, childID, _ := seedSpawnRelationship(t, repo, ctx, chatID, db.ThreadStatusRunning)

	tool := NewSpawnSendTool(SpawnSendDeps{Store: rowreads.WithRepo(repo), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), Tree: store.NewToolCallExtStore(repo.ORM()), Notifier: nil})
	rc := rctx.NewToolContext(ctx, chatID, parentID, nil, nil)

	resp := runSpawnSend(t, tool, rc, SpawnSendParams{AgentID: childID, Subject: "  Status check  ", Message: "status check"})
	require.False(t, resp.IsError, "response: %+v", resp)
	require.Contains(t, resp.Content, "Queued for delivery")
	require.Contains(t, resp.Content, "It has NOT been read yet")

	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), childID)
	require.NoError(t, err)
	require.Len(t, queued, 1)
	require.Equal(t, "status check", queued[0].Body)
	require.Equal(t, "Status check", queued[0].Subject, "the subject is persisted, trimmed")
	require.Equal(t, parentID, queued[0].FromThreadID)
}

// TestSpawnSend_RejectsBadSubject: the subject is the one line the transcript
// shows for the message, so it must exist, be one line and be short. A bad
// one is refused (and nothing queued) rather than silently truncated.
func TestSpawnSend_RejectsBadSubject(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	chatID := uuid.New().String()
	createTestChat(t, repo, chatID)

	parentID, childID, _ := seedSpawnRelationship(t, repo, ctx, chatID, db.ThreadStatusRunning)
	tool := NewSpawnSendTool(SpawnSendDeps{Store: rowreads.WithRepo(repo), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), Tree: store.NewToolCallExtStore(repo.ORM()), Notifier: nil})
	rc := rctx.NewToolContext(ctx, chatID, parentID, nil, nil)

	for name, tc := range map[string]struct{ subject, wantErr string }{
		"missing":   {subject: "   ", wantErr: "subject is required"},
		"multiline": {subject: "line one\nline two", wantErr: "single line"},
		"too long":  {subject: strings.Repeat("x", spawnSendMaxSubjectRunes+1), wantErr: "at most 100"},
	} {
		resp := runSpawnSend(t, tool, rc, SpawnSendParams{AgentID: childID, Subject: tc.subject, Message: "body"})
		require.True(t, resp.IsError, "%s: response: %+v", name, resp)
		require.Contains(t, resp.Content, tc.wantErr, name)
	}

	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), childID)
	require.NoError(t, err)
	require.Empty(t, queued, "a refused send queues nothing")
}

// recordingAgentMessageNotifier captures doorbell rings.
type recordingAgentMessageNotifier struct {
	rings []struct{ chatID, threadID string }
}

func (n *recordingAgentMessageNotifier) NotifyAgentMessageQueued(_ context.Context, chatID, toThreadID string) {
	n.rings = append(n.rings, struct{ chatID, threadID string }{chatID, toThreadID})
}

// TestSpawnSend_ChildToParent_RingsMailboxDoorbell is the agent-to-agent half
// of the mailbox deadlock.
//
// A child reporting up to its parent is the WORST case for this bug, not an
// edge case: the parent is parked in awaitLiveDetachedSpawns precisely
// because this child (and its siblings) are still running, and delivery only
// happens at a loop-step boundary the parked parent never reaches. Queuing
// without a doorbell means the message waits for a SIBLING to finish — and if
// this child is the last one, the parent's gate wakes for the completion,
// exits, and the message is marked undelivered having never been read.
func TestSpawnSend_ChildToParent_RingsMailboxDoorbell(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	chatID := uuid.New().String()
	createTestChat(t, repo, chatID)

	parentID, childID, _ := seedSpawnRelationship(t, repo, ctx, chatID, db.ThreadStatusRunning)

	notifier := &recordingAgentMessageNotifier{}
	tool := NewSpawnSendTool(SpawnSendDeps{Store: rowreads.WithRepo(repo), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), Tree: store.NewToolCallExtStore(repo.ORM()), Notifier: notifier})
	// The CHILD is the caller here, messaging its parent.
	rc := rctx.NewToolContext(ctx, chatID, childID, nil, nil)

	resp := runSpawnSend(t, tool, rc, SpawnSendParams{AgentID: parentID, Subject: "Status", Message: "found the root cause"})
	require.False(t, resp.IsError, "response: %+v", resp)

	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), parentID)
	require.NoError(t, err)
	require.Len(t, queued, 1)
	require.Equal(t, childID, queued[0].FromThreadID)

	require.Len(t, notifier.rings, 1,
		"a message to a parent parked on its sub-agents must wake it, not wait for a sibling to finish")
	require.Equal(t, chatID, notifier.rings[0].chatID)
	require.Equal(t, parentID, notifier.rings[0].threadID,
		"the doorbell must name the RECIPIENT thread so the right gate wakes")
}

// A refused send must not ring the doorbell: there is no row to drain, and
// waking a parked parent to find an empty mailbox is a wasted turn.
func TestSpawnSend_RefusedSend_DoesNotRingDoorbell(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	chatID := uuid.New().String()
	createTestChat(t, repo, chatID)

	parentID, childID, _ := seedSpawnRelationship(t, repo, ctx, chatID, db.ThreadStatusCompleted)

	notifier := &recordingAgentMessageNotifier{}
	tool := NewSpawnSendTool(SpawnSendDeps{Store: rowreads.WithRepo(repo), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), Tree: store.NewToolCallExtStore(repo.ORM()), Notifier: notifier})
	rc := rctx.NewToolContext(ctx, chatID, parentID, nil, nil)

	resp := runSpawnSend(t, tool, rc, SpawnSendParams{AgentID: childID, Subject: "Status", Message: "are you there?"})
	require.True(t, resp.IsError)
	require.Empty(t, notifier.rings, "nothing was queued, so there is nothing to wake for")
}

// A nil notifier must not panic. The daemon runtime builds a tools factory
// with no Temporal connection at all, and spawn_send has to keep working
// there — degraded to next-boundary delivery, not broken.
func TestSpawnSend_NilNotifier_StillQueues(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	chatID := uuid.New().String()
	createTestChat(t, repo, chatID)

	parentID, childID, _ := seedSpawnRelationship(t, repo, ctx, chatID, db.ThreadStatusRunning)

	tool := NewSpawnSendTool(SpawnSendDeps{Store: rowreads.WithRepo(repo), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), Tree: store.NewToolCallExtStore(repo.ORM()), Notifier: nil})
	rc := rctx.NewToolContext(ctx, chatID, parentID, nil, nil)

	resp := runSpawnSend(t, tool, rc, SpawnSendParams{AgentID: childID, Subject: "Status", Message: "still queued"})
	require.False(t, resp.IsError, "response: %+v", resp)

	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), childID)
	require.NoError(t, err)
	require.Len(t, queued, 1)
}

// A sub-agent that was never told its parent's id still reaches it:
// agent_id "parent" names the caller's own parent (agent bug reports
// ee4d601f, fa74b909). A top-level chat has none, and is told so.
func TestSpawnSend_ParentAlias(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	chatID := uuid.New().String()
	createTestChat(t, repo, chatID)

	parentID, childID, _ := seedSpawnRelationship(t, repo, ctx, chatID, db.ThreadStatusRunning)
	tool := NewSpawnSendTool(SpawnSendDeps{Store: rowreads.WithRepo(repo), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), Tree: store.NewToolCallExtStore(repo.ORM()), Notifier: nil})

	resp := runSpawnSend(t, tool, rctx.NewToolContext(ctx, chatID, childID, nil, nil),
		SpawnSendParams{AgentID: " Parent ", Subject: "Blocked", Message: "need the DB URL"})
	require.False(t, resp.IsError, "response: %+v", resp)
	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), parentID)
	require.NoError(t, err)
	require.Len(t, queued, 1)
	require.Equal(t, childID, queued[0].FromThreadID)

	resp = runSpawnSend(t, tool, rctx.NewToolContext(ctx, chatID, parentID, nil, nil),
		SpawnSendParams{AgentID: "parent", Subject: "Hi", Message: "anyone there?"})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "top-level chat")
}

// A branched chat's own thread records the thread it was branched from as its
// parent. That is another conversation, not an agent of this one: the branch
// is a top-level chat, and cannot message it by alias, id or prefix.
func TestSpawnSend_BranchHasNoParentAgent(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	sourceChat, branchChat := uuid.New().String(), uuid.New().String()
	createTestChat(t, repo, sourceChat)
	createTestChat(t, repo, branchChat)
	source, _, _ := seedSpawnRelationship(t, repo, ctx, sourceChat, db.ThreadStatusRunning)
	_, err := rowreads.Of(repo).CreateThread(ctx, &db.Thread{
		ID: branchChat, ChatID: branchChat, ParentThreadID: &source,
		Origin: db.ThreadOriginMain, Status: db.ThreadStatusRunning, CreatedAt: time.Now(),
	})
	require.NoError(t, err)
	tool := NewSpawnSendTool(SpawnSendDeps{Store: rowreads.WithRepo(repo), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), Tree: store.NewToolCallExtStore(repo.ORM()), Notifier: nil})

	for _, agentID := range []string{"parent", source, source[:8]} {
		resp := runSpawnSend(t, tool, rctx.NewToolContext(ctx, branchChat, branchChat, nil, nil),
			SpawnSendParams{AgentID: agentID, Subject: "Hi", Message: "anyone there?"})
		require.True(t, resp.IsError, "agent_id %q: %+v", agentID, resp)
	}
	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), source)
	require.NoError(t, err)
	require.Empty(t, queued)
}

// TestSpawnSend_ToFinishedAgent_FailsWithGuidance is the spec §7.4
// regression: messaging a finished agent must fail loudly with a pointer to
// spawn(agent_id=...), never silently no-op or resurrect the thread.
func TestSpawnSend_ToFinishedAgent_FailsWithGuidance(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	chatID := uuid.New().String()
	createTestChat(t, repo, chatID)

	parentID, childID, _ := seedSpawnRelationship(t, repo, ctx, chatID, db.ThreadStatusCompleted)

	tool := NewSpawnSendTool(SpawnSendDeps{Store: rowreads.WithRepo(repo), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), Tree: store.NewToolCallExtStore(repo.ORM()), Notifier: nil})
	rc := rctx.NewToolContext(ctx, chatID, parentID, nil, nil)

	resp := runSpawnSend(t, tool, rc, SpawnSendParams{AgentID: childID, Subject: "Status", Message: "are you still there?"})
	require.True(t, resp.IsError, "sending to a finished agent must fail, not silently succeed")
	require.Contains(t, resp.Content, "spawn(agent_id=")
	require.Contains(t, resp.Content, "already finished")
	require.Contains(t, resp.Content, "Nothing was queued")
	require.Contains(t, resp.Content, "declined its last turn, do not resume it")

	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), childID)
	require.NoError(t, err)
	require.Empty(t, queued, "no message may be enqueued for a finished agent — a silent no-op is exactly what the spec forbids")
}

// A sub-agent that stopped on a failure is not finished: its parent's message
// resumes it. spawn_send queues the row and rings the agent's doorbell, and the
// run relaunches the agent to read it — the same resume spawn(agent_id=...)
// does, without the parent having to know the difference.
func TestSpawnSend_ToFailedChild_ResumesIt(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	chatID := uuid.New().String()
	createTestChat(t, repo, chatID)

	parentID, childID, _ := seedSpawnRelationship(t, repo, ctx, chatID, db.ThreadStatusFailed)

	notifier := &recordingAgentMessageNotifier{}
	tool := NewSpawnSendTool(SpawnSendDeps{Store: rowreads.WithRepo(repo), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), Tree: store.NewToolCallExtStore(repo.ORM()), Notifier: notifier})
	rc := rctx.NewToolContext(ctx, chatID, parentID, nil, nil)

	resp := runSpawnSend(t, tool, rc, SpawnSendParams{AgentID: childID, Subject: "Status", Message: "use the other provider and carry on"})
	require.False(t, resp.IsError, "a failed sub-agent must be resumable by its parent's message: %+v", resp)
	require.Contains(t, resp.Content, "resum", "the receipt must say the message resumes the agent")
	require.Contains(t, resp.Content, "It has NOT been read yet")

	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), childID)
	require.NoError(t, err)
	require.Len(t, queued, 1)
	require.Equal(t, "use the other provider and carry on", queued[0].Body)

	require.Len(t, notifier.rings, 1, "the doorbell is what resumes a stopped agent")
	require.Equal(t, childID, notifier.rings[0].threadID)
}

// Without a doorbell nothing can resume a stopped agent, so the message would
// sit queued forever. Refuse, and point at spawn(agent_id=...).
func TestSpawnSend_ToFailedChild_WithoutDoorbell_FailsWithGuidance(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	chatID := uuid.New().String()
	createTestChat(t, repo, chatID)

	parentID, childID, _ := seedSpawnRelationship(t, repo, ctx, chatID, db.ThreadStatusFailed)

	tool := NewSpawnSendTool(SpawnSendDeps{Store: rowreads.WithRepo(repo), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), Tree: store.NewToolCallExtStore(repo.ORM()), Notifier: nil})
	rc := rctx.NewToolContext(ctx, chatID, parentID, nil, nil)

	resp := runSpawnSend(t, tool, rc, SpawnSendParams{AgentID: childID, Subject: "Status", Message: "carry on"})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "spawn(agent_id=")

	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), childID)
	require.NoError(t, err)
	require.Empty(t, queued)
}

// A sub-agent the user stopped is finished, exactly like a completed one.
func TestSpawnSend_ToCancelledChild_FailsWithGuidance(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	chatID := uuid.New().String()
	createTestChat(t, repo, chatID)

	parentID, childID, _ := seedSpawnRelationship(t, repo, ctx, chatID, db.ThreadStatusCancelled)

	notifier := &recordingAgentMessageNotifier{}
	tool := NewSpawnSendTool(SpawnSendDeps{Store: rowreads.WithRepo(repo), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), Tree: store.NewToolCallExtStore(repo.ORM()), Notifier: notifier})
	rc := rctx.NewToolContext(ctx, chatID, parentID, nil, nil)

	resp := runSpawnSend(t, tool, rc, SpawnSendParams{AgentID: childID, Subject: "Status", Message: "carry on"})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "already finished")
	require.Empty(t, notifier.rings)
}

func TestSpawnSend_ToSibling_Rejected(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	chatID := uuid.New().String()
	createTestChat(t, repo, chatID)

	parentID, _, _ := seedSpawnRelationship(t, repo, ctx, chatID, db.ThreadStatusRunning)
	// A second, unrelated thread — not a child of parentID.
	otherID := uuid.New().String()
	now := time.Now()
	_, err := rowreads.Of(repo).CreateThread(ctx, &db.Thread{
		ID: otherID, ChatID: chatID, Origin: db.ThreadOriginMain,
		Status: db.ThreadStatusRunning, CreatedAt: now,
	})
	require.NoError(t, err)

	tool := NewSpawnSendTool(SpawnSendDeps{Store: rowreads.WithRepo(repo), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), Tree: store.NewToolCallExtStore(repo.ORM()), Notifier: nil})
	rc := rctx.NewToolContext(ctx, chatID, parentID, nil, nil)

	resp := runSpawnSend(t, tool, rc, SpawnSendParams{AgentID: otherID, Subject: "Status", Message: "hello"})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "parent")
}

// A sub-agent messaging its own parent is the reverse relationship spawn_send
// must also allow per spec §4.4/§4.3.
func TestSpawnSend_ChildToParent_Allowed(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	chatID := uuid.New().String()
	createTestChat(t, repo, chatID)

	parentID, childID, _ := seedSpawnRelationship(t, repo, ctx, chatID, db.ThreadStatusRunning)

	tool := NewSpawnSendTool(SpawnSendDeps{Store: rowreads.WithRepo(repo), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), Tree: store.NewToolCallExtStore(repo.ORM()), Notifier: nil})
	// Called FROM the child thread, addressed TO the parent.
	rc := rctx.NewToolContext(ctx, chatID, childID, nil, nil)

	resp := runSpawnSend(t, tool, rc, SpawnSendParams{AgentID: parentID, Subject: "Status", Message: "I need clarification"})
	require.False(t, resp.IsError, "response: %+v", resp)

	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), parentID)
	require.NoError(t, err)
	require.Len(t, queued, 1)
	require.Equal(t, childID, queued[0].FromThreadID)
}
