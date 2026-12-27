// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/approvalwrite"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// TestApprovalCreateActivity_Basic creates an approval and verifies the output
// contains the approval_id and already_resolved=false.
func TestApprovalCreateActivity_Basic(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()

	ctx := context.Background()

	userID := uuid.New().String()
	projectID := uuid.New().String()
	chatID := uuid.New().String()
	workflowID := uuid.New().String()

	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)
	h.CreateTestWorkflow(ctx, workflowID, chatID)

	activity := NewApprovalCreateActivity(approvalCreateDeps(rowreads.WithRepo(h.Repo())))

	input := ApprovalCreateInput{
		ChatID:             chatID,
		WorkflowID:         workflowID,
		TemporalWorkflowID: workflowID,
		StepID:             "agent_loop",
		Title:              "Deploy to production?",
	}

	var output ApprovalCreateOutput
	err := h.ExecuteActivity(activity.Execute, input, &output)
	require.NoError(t, err)
	assert.NotEmpty(t, output.ApprovalID)
	assert.False(t, output.AlreadyResolved)
}

// TestApprovalCreateActivity_MarksChatUnread verifies that when a new approval is created,
// the chat is marked as unread so the UI shows a notification badge.
func TestApprovalCreateActivity_MarksChatUnread(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()

	ctx := context.Background()

	userID := uuid.New().String()
	projectID := uuid.New().String()
	chatID := uuid.New().String()
	workflowID := uuid.New().String()

	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)
	h.CreateTestWorkflow(ctx, workflowID, chatID)

	activity := NewApprovalCreateActivity(approvalCreateDeps(rowreads.WithRepo(h.Repo())))

	input := ApprovalCreateInput{
		ChatID:             chatID,
		WorkflowID:         workflowID,
		TemporalWorkflowID: workflowID,
		StepID:             "agent_loop",
		Title:              "Deploy to production?",
	}

	var output ApprovalCreateOutput
	err := h.ExecuteActivity(activity.Execute, input, &output)
	require.NoError(t, err)
	assert.NotEmpty(t, output.ApprovalID)

	// Verify chat was marked as unread
	chat, err := store.GetChat(ctx, h.Repo().ORM(), chatID)
	require.NoError(t, err)
	assert.True(t, chat.Unread,
		"Chat should be marked as unread after approval creation")
}

// TestApprovalCreateActivity_EmitsApprovalUpdate verifies that creating an approval emits
// a chat_update with type "approval" and status "pending".
func TestApprovalCreateActivity_EmitsApprovalUpdate(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()

	ctx := context.Background()

	userID := uuid.New().String()
	projectID := uuid.New().String()
	chatID := uuid.New().String()
	workflowID := uuid.New().String()

	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)
	h.CreateTestWorkflow(ctx, workflowID, chatID)

	activity := NewApprovalCreateActivity(approvalCreateDeps(rowreads.WithRepo(h.Repo())))

	input := ApprovalCreateInput{
		ChatID:             chatID,
		WorkflowID:         workflowID,
		TemporalWorkflowID: workflowID,
		StepID:             "agent_loop",
		Title:              "Deploy to production?",
	}

	var output ApprovalCreateOutput
	err := h.ExecuteActivity(activity.Execute, input, &output)
	require.NoError(t, err)
	assert.NotEmpty(t, output.ApprovalID)

	// Query chat_updates table to verify the approval update was emitted
	var count int
	err = h.DB().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM chat_updates WHERE chat_id = $1 AND update_type = $2`,
		chatID, int32(db.UpdateTypeApproval),
	).Scan(&count)
	require.NoError(t, err)
	assert.Equal(t, 1, count, "Expected exactly 1 approval chat_update to be emitted")

	// The update names the workflow that raised the approval, so a client
	// replaying the feed attributes it to its run after it resolves.
	var data string
	err = h.DB().QueryRowContext(ctx,
		`SELECT data FROM chat_updates WHERE chat_id = $1 AND update_type = $2`,
		chatID, int32(db.UpdateTypeApproval),
	).Scan(&data)
	require.NoError(t, err)
	assert.Contains(t, data, `"workflow_id":"default-test-workflow-id"`)
}

// TestApprovalCreateActivity_UpdateCarriesConnectionProposal: the live card
// is built from the chat update alone, so without the proposal it would show
// an Approve the server refuses instead of Connect.
func TestApprovalCreateActivity_UpdateCarriesConnectionProposal(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()

	ctx := context.Background()

	userID := uuid.New().String()
	projectID := uuid.New().String()
	chatID := uuid.New().String()
	workflowID := uuid.New().String()

	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)
	h.CreateTestWorkflow(ctx, workflowID, chatID)

	proposal := core.ConnectionProposal{IntegrationID: "slack", IntegrationName: "Slack", Scope: core.ConnectionProposalPersonal, Reason: "Post the report"}
	input := ApprovalCreateInput{
		ChatID:             chatID,
		WorkflowID:         workflowID,
		TemporalWorkflowID: workflowID,
		StepID:             "agent_loop",
		Title:              "The agent asks you to connect Slack.",
		ToolCallID:         "call-1",
		ToolName:           "propose_connection",
		ConnectionProposal: &proposal,
	}
	var output ApprovalCreateOutput
	require.NoError(t, h.ExecuteActivity(NewApprovalCreateActivity(approvalCreateDeps(rowreads.WithRepo(h.Repo()))).Execute, input, &output))

	var data string
	require.NoError(t, h.DB().QueryRowContext(ctx,
		`SELECT data FROM chat_updates WHERE chat_id = $1 AND update_type = $2`,
		chatID, int32(db.UpdateTypeApproval),
	).Scan(&data))
	var update struct {
		Proposal *core.ConnectionProposal `json:"connection_proposal"`
	}
	require.NoError(t, json.Unmarshal([]byte(data), &update))
	require.NotNil(t, update.Proposal)
	assert.Equal(t, proposal, *update.Proposal)
}

// TestApprovalCreateActivity_Idempotency verifies that calling ApprovalCreate with a
// pre-existing pending approval for the same entity ID returns the existing approval
// rather than creating a duplicate.
func TestApprovalCreateActivity_Idempotency(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()

	ctx := context.Background()

	userID := uuid.New().String()
	projectID := uuid.New().String()
	chatID := uuid.New().String()
	workflowID := uuid.New().String()

	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)
	h.CreateTestWorkflow(ctx, workflowID, chatID)

	// The entity ID is built as "<workflowExecID>:<runID>:<activityID>".
	// In the Temporal test environment, workflowExecID = "default-test-workflow-id",
	// runID = "default-test-run-id" and activityID is an auto-incrementing counter. We pre-create a pending approval
	// with the entity ID that the next ExecuteActivity call will use.
	// The first call to ExecuteActivity with a fresh env gets activityID "0".
	entityID := "default-test-workflow-id:default-test-run-id:0"
	metadata := `{"run_id":"default-test-run-id","step_id":"agent_loop"}`
	existingApprovalID := uuid.New().String()
	err := approvalwrite.NewFromRepo(h.Repo(), db.ChatActivity(h.Repo())).CreateApproval(ctx, &db.Approval{
		ID:                 existingApprovalID,
		ChatID:             chatID,
		ApprovalType:       int32(reliantv1.ApprovalType_APPROVAL_TYPE_WORKFLOW_STEP),
		EntityID:           entityID,
		Status:             int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING),
		Title:              "Deploy to production?",
		Metadata:           &metadata,
		TemporalWorkflowID: workflowID,
		CreatedAt:          time.Now().UTC(),
	})
	require.NoError(t, err)

	activity := NewApprovalCreateActivity(approvalCreateDeps(rowreads.WithRepo(h.Repo())))
	input := ApprovalCreateInput{
		ChatID:             chatID,
		WorkflowID:         workflowID,
		TemporalWorkflowID: workflowID,
		StepID:             "agent_loop",
		Title:              "Deploy to production?",
	}

	var output ApprovalCreateOutput
	err = h.ExecuteActivity(activity.Execute, input, &output)
	require.NoError(t, err)

	// Should return the existing approval, not create a new one
	assert.Equal(t, existingApprovalID, output.ApprovalID)
	assert.False(t, output.AlreadyResolved)
}

// TestApprovalCreateActivity_ThreadIDAttribution verifies that an approval raised
// from within a spawned sub-agent's thread carries THAT thread's id, not the
// parent chat's root thread and not NULL. This is the fix for spec §7.6: with
// several agents live at once, spawn_status must be able to say which agent is
// gated, which requires the approval to name its own thread rather than the
// chat as a whole.
func TestApprovalCreateActivity_ThreadIDAttribution(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()

	ctx := context.Background()

	userID := uuid.New().String()
	projectID := uuid.New().String()
	chatID := uuid.New().String()
	workflowID := uuid.New().String()

	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)
	h.CreateTestWorkflow(ctx, workflowID, chatID)

	// The chat's own root thread (created by CreateTestChat, ID == chatID)
	// stands in for the parent conversation. A spawned sub-agent runs in its
	// own, separate thread underneath the same chat.
	parentThreadID := chatID
	subAgentThreadID := uuid.New().String()
	h.CreateTestThread(ctx, chatID, subAgentThreadID)

	activity := NewApprovalCreateActivity(approvalCreateDeps(rowreads.WithRepo(h.Repo())))

	input := ApprovalCreateInput{
		ChatID:             chatID,
		WorkflowID:         workflowID,
		TemporalWorkflowID: workflowID,
		ThreadID:           subAgentThreadID,
		StepID:             "agent_loop",
		Title:              "Deploy to production?",
	}

	var output ApprovalCreateOutput
	err := h.ExecuteActivity(activity.Execute, input, &output)
	require.NoError(t, err)
	assert.NotEmpty(t, output.ApprovalID)

	stored, err := store.GetApproval(ctx, h.Repo().ORM(), output.ApprovalID)
	require.NoError(t, err)
	require.NotNil(t, stored.ThreadID, "approval must carry the raising thread's id, not NULL")
	assert.Equal(t, subAgentThreadID, *stored.ThreadID,
		"approval must be attributed to the sub-agent's own thread")
	assert.NotEqual(t, parentThreadID, *stored.ThreadID,
		"approval must not be misattributed to the parent chat's root thread")
}

// TestApprovalCreateActivity_ThreadIDOmittedIsNull verifies that when no thread
// is available (the empty-string case ApprovalCreateInput.ThreadID uses to mean
// "not applicable"), the persisted approval leaves thread_id NULL rather than
// guessing at an attribution.
func TestApprovalCreateActivity_ThreadIDOmittedIsNull(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()

	ctx := context.Background()

	userID := uuid.New().String()
	projectID := uuid.New().String()
	chatID := uuid.New().String()
	workflowID := uuid.New().String()

	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)
	h.CreateTestWorkflow(ctx, workflowID, chatID)

	activity := NewApprovalCreateActivity(approvalCreateDeps(rowreads.WithRepo(h.Repo())))

	input := ApprovalCreateInput{
		ChatID:             chatID,
		WorkflowID:         workflowID,
		TemporalWorkflowID: workflowID,
		StepID:             "agent_loop",
		Title:              "Deploy to production?",
	}

	var output ApprovalCreateOutput
	err := h.ExecuteActivity(activity.Execute, input, &output)
	require.NoError(t, err)

	stored, err := store.GetApproval(ctx, h.Repo().ORM(), output.ApprovalID)
	require.NoError(t, err)
	assert.Nil(t, stored.ThreadID, "no thread supplied should leave thread_id NULL, never guessed")
}

// TestApprovalCreateActivity_IdempotencyAlreadyResolved verifies that if the existing
// approval is already resolved (approved/denied), ApprovalCreate returns
// AlreadyResolved=true with the correct status and action_taken.
func TestApprovalCreateActivity_IdempotencyAlreadyResolved(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()

	ctx := context.Background()

	userID := uuid.New().String()
	projectID := uuid.New().String()
	chatID := uuid.New().String()
	workflowID := uuid.New().String()

	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)
	h.CreateTestWorkflow(ctx, workflowID, chatID)

	// Pre-create an already-resolved approval with the entity ID the test env will use.
	entityID := "default-test-workflow-id:default-test-run-id:0"
	metadata := `{"run_id":"default-test-run-id","step_id":"agent_loop"}`
	existingApprovalID := uuid.New().String()
	actionTaken := "deploy"
	err := approvalwrite.NewFromRepo(h.Repo(), db.ChatActivity(h.Repo())).CreateApproval(ctx, &db.Approval{
		ID:                 existingApprovalID,
		ChatID:             chatID,
		ApprovalType:       int32(reliantv1.ApprovalType_APPROVAL_TYPE_WORKFLOW_STEP),
		EntityID:           entityID,
		Status:             int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING),
		Title:              "Deploy to production?",
		Metadata:           &metadata,
		TemporalWorkflowID: workflowID,
		CreatedAt:          time.Now().UTC(),
	})
	require.NoError(t, err)

	// Resolve the approval
	err = approvalwrite.NewFromRepo(h.Repo(), db.ChatActivity(h.Repo())).UpdateApprovalStatus(ctx, existingApprovalID,
		int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED),
		nil, &actionTaken, nil)
	require.NoError(t, err)

	activity := NewApprovalCreateActivity(approvalCreateDeps(rowreads.WithRepo(h.Repo())))
	input := ApprovalCreateInput{
		ChatID:             chatID,
		WorkflowID:         workflowID,
		TemporalWorkflowID: workflowID,
		StepID:             "agent_loop",
		Title:              "Deploy to production?",
	}

	var output ApprovalCreateOutput
	err = h.ExecuteActivity(activity.Execute, input, &output)
	require.NoError(t, err)

	assert.Equal(t, existingApprovalID, output.ApprovalID)
	assert.True(t, output.AlreadyResolved, "Should report approval as already resolved")
	assert.Equal(t, "approved", output.Status)
	assert.Equal(t, "deploy", output.ActionTaken)
}

// An approval about one of the run's own tool calls is a TOOL_CALL approval
// that names the call, and carries the batch the step raised it in; an
// approval node's carries neither.
func TestApprovalCreateActivity_ToolCallBatch(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx := context.Background()
	userID, projectID, chatID, workflowID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)
	h.CreateTestWorkflow(ctx, workflowID, chatID)

	var output ApprovalCreateOutput
	require.NoError(t, h.ExecuteActivity(NewApprovalCreateActivity(approvalCreateDeps(rowreads.WithRepo(h.Repo()))).Execute, ApprovalCreateInput{
		ChatID: chatID, WorkflowID: workflowID, TemporalWorkflowID: workflowID, StepID: "agent_loop",
		Title: "Approval: enable_trigger", ToolCallID: "call-1", BatchID: "batch-1",
	}, &output))
	stored, err := store.GetApproval(ctx, h.Repo().ORM(), output.ApprovalID)
	require.NoError(t, err)
	assert.Equal(t, int32(reliantv1.ApprovalType_APPROVAL_TYPE_TOOL_CALL), stored.ApprovalType)
	require.NotNil(t, stored.BatchID)
	assert.Equal(t, "batch-1", *stored.BatchID)
	require.NotNil(t, stored.Metadata)
	assert.Contains(t, *stored.Metadata, `"tool_call_id":"call-1"`)

	var step ApprovalCreateOutput
	require.NoError(t, h.ExecuteActivity(NewApprovalCreateActivity(approvalCreateDeps(rowreads.WithRepo(h.Repo()))).Execute, ApprovalCreateInput{
		ChatID: chatID, WorkflowID: workflowID, TemporalWorkflowID: workflowID, StepID: "approve", Title: "Deploy?",
	}, &step))
	stored, err = store.GetApproval(ctx, h.Repo().ORM(), step.ApprovalID)
	require.NoError(t, err)
	assert.Equal(t, int32(reliantv1.ApprovalType_APPROVAL_TYPE_WORKFLOW_STEP), stored.ApprovalType)
	assert.Nil(t, stored.BatchID)
}
