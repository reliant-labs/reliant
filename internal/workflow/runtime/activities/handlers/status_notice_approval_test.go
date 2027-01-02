// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/approvalkind"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
)

// A status notice card is its chat's owner's alone, carries what it shows,
// and hands back the grant it was approved with.
func TestApprovalCreateActivity_StatusNoticeCard(t *testing.T) {
	t.Parallel()
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx := context.Background()
	userID, projectID, chatID, workflowID := uuid.New().String(), uuid.New().String(), uuid.New().String(), uuid.New().String()
	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)
	h.CreateTestWorkflow(ctx, workflowID, chatID)

	card := core.StatusNoticeCard{Environment: "prod", GrantRequestJSON: `{"incidentId":"si_1"}`}
	input := ApprovalCreateInput{
		ChatID: chatID, WorkflowID: workflowID, TemporalWorkflowID: workflowID, StepID: "agent_loop",
		Title: "Publish it?", ToolCallID: "call-1", ToolName: tools.ToolManageStatusNotice, StatusNotice: &card,
	}
	var out ApprovalCreateOutput
	require.NoError(t, h.ExecuteActivity(NewApprovalCreateActivity(approvalCreateDeps(rowreads.WithRepo(h.Repo()))).Execute, input, &out))
	stored, err := store.GetApproval(ctx, h.Repo().ORM(), out.ApprovalID)
	require.NoError(t, err)
	require.Equal(t, card, *stored.StatusNotice())
	assert.True(t, stored.OwnerOnly())
	assert.Equal(t, approvalkind.Owner, approvalkind.Stored(stored.MinRole))
	assert.Empty(t, stored.StatusNoticeGrantID())

	approved := `{"status_notice_grant_id":"grant-1"}`
	stored.Metadata, stored.Status = &approved, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED)
	got := approvalOutput(stored)
	assert.True(t, got.AlreadyResolved)
	assert.Equal(t, "grant-1", got.StatusNoticeGrantID)
}

// A retried activity does not run the call again, and tells the model to read
// the notice: the card was decided in the workflow, so none is asked again.
func TestExecuteTools_ActivityRetryOfAStatusNoticeReadsTheNotice(t *testing.T) {
	t.Parallel()
	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()
	executor := newMockToolExecutor()
	a := NewExecuteToolsActivity(ExecuteToolsDeps{Store: rowreads.WithRepo(f.h.Repo()), Rows: workspaceRowsOf(f.h.Repo()), ToolCalls: toolCallsOf(f.h.Repo()), ToolExecutor: executor})

	toolCallID := "toolu_" + uuid.New().String()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	// A second attempt, which the test environment can't set itself.
	retried := func(ctx context.Context) (message.ToolResult, error) {
		return a.executeSingleTool(ctx, nil, f.chatID, f.chatID, tools.ToolManageStatusNotice,
			`{"action":"publish"}`, toolCallID, "activity-1", "run-1", 2, "", nil), nil
	}
	env.RegisterActivity(retried)
	value, err := env.ExecuteActivity(retried)
	require.NoError(t, err)
	var result message.ToolResult
	require.NoError(t, value.Get(&result))
	assert.True(t, result.IsError)
	assert.Contains(t, result.Content, "outcome unknown")
	assert.Contains(t, result.Content, "action=list")
	assert.Zero(t, executor.GetExecutionCount(toolCallID))
}
