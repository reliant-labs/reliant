package runtime

import (
	"context"
	"testing"
	"time"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/workflow"
)

// workflowEditRun is one turn with a single workflow tool call through
// executeWithActivationApprovals: how many previews and cards it made, and
// what ExecuteTools was handed.
type workflowEditRun struct {
	previews, creates int
	executed          types.RuntimeContext
}

// runWorkflowEdit runs a turn whose one call is tool, offered to the model,
// with preview standing in for the tool's PrepareAutomation. oldHistory
// replays it as a history recorded before workflowSecretApprovalsChangeID.
func runWorkflowEdit(t *testing.T, tool string, unattended, oldHistory bool, preview types.AutomationApprovalPreview) workflowEditRun {
	t.Helper()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	if oldHistory {
		env.OnGetVersion(workflowSecretApprovalsChangeID, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	}
	var run workflowEditRun
	env.RegisterActivityWithOptions(func(_ context.Context, in types.AutomationApprovalInput) (types.AutomationApprovalPreview, error) {
		run.previews++
		require.Equal(t, tool, in.ToolName)
		require.Equal(t, unattended, in.Unattended)
		return preview, nil
	}, activity.RegisterOptions{Name: "AutomationApprovalPreview"})
	env.RegisterActivityWithOptions(func(_ context.Context, in map[string]interface{}) (map[string]interface{}, error) {
		run.creates++
		require.Equal(t, preview.Title, in["title"])
		require.Equal(t, tool, in["tool_name"])
		return map[string]interface{}{"approval_id": "approval"}, nil
	}, activity.RegisterOptions{Name: "ApprovalCreate"})
	env.RegisterActivityWithOptions(func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{"success": true}, nil
	}, activity.RegisterOptions{Name: "ApprovalResolve"})
	env.RegisterActivityWithOptions(func(_ context.Context, in types.ActivityInput) (map[string]interface{}, error) {
		run.executed = in.Runtime
		return map[string]interface{}{}, nil
	}, activity.RegisterOptions{Name: "ExecuteTools"})
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow("signal.approval.approval", map[string]interface{}{"status": "approved"})
	}, time.Second)
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ac := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
		node := &pb.Node{Args: &pb.Node_ExecuteTools{ExecuteTools: &pb.ExecuteToolsArgs{
			Capabilities:      &pb.ToolCapabilities{Offered: []string{tool}},
			ResolvedToolCalls: []*pb.ToolCallMsg{{Id: "call", Name: tool, Input: `{"id":"wf","old_string":"a","new_string":"b"}`}},
		}}}
		return executeWithActivationApprovals(ctx, ac, types.RuntimeContext{ChatID: "chat", Thread: "thread"}, node, unattended).Get(ctx, nil)
	})
	require.NoError(t, env.GetWorkflowError())
	return run
}

// create_workflow, edit_workflow and write_workflow are previewed: a change
// to a workflow with secrets raises the person's card and binds the call to
// the approved hash; one without secrets runs with no card, as before.
func TestWorkflowEditCallsAskForACardWhenTheirPreviewDoes(t *testing.T) {
	card := types.AutomationApprovalPreview{Title: "Allow the agent to edit workflow “crm-sync”? It declares secrets; check where its requests send them.", Hash: "workflow_secrets:v1:abc"}
	for _, tool := range []string{names.ToolCreateWorkflow, names.ToolEditWorkflow, names.ToolWriteWorkflow} {
		t.Run(tool, func(t *testing.T) {
			require.True(t, isWorkflowEditCall(tool))

			run := runWorkflowEdit(t, tool, false, false, card)
			require.Equal(t, 1, run.previews)
			require.Equal(t, 1, run.creates)
			require.Equal(t, card.Hash, run.executed.ActivationApprovals["call"])
			require.Empty(t, run.executed.ActivationRefusals)

			run = runWorkflowEdit(t, tool, false, false, types.AutomationApprovalPreview{NoApproval: true})
			require.Equal(t, 1, run.previews)
			require.Zero(t, run.creates, "a workflow without secrets raises no card")
			require.Empty(t, run.executed.ActivationApprovals)
			require.Empty(t, run.executed.ActivationRefusals)
		})
	}
}

// An unattended run is refused a change that needs a card, without one.
func TestWorkflowEditCallsUnattendedAreRefused(t *testing.T) {
	run := runWorkflowEdit(t, names.ToolEditWorkflow, true, false, types.AutomationApprovalPreview{Title: "card", Hash: "workflow_secrets:v1:abc"})
	require.Equal(t, 1, run.previews)
	require.Zero(t, run.creates)
	require.Empty(t, run.executed.ActivationApprovals)
	require.NotEmpty(t, run.executed.ActivationRefusals["call"])

	run = runWorkflowEdit(t, names.ToolEditWorkflow, true, false, types.AutomationApprovalPreview{Refusal: "Workflow change could not be validated for approval: unattended. Nothing changed."})
	require.Zero(t, run.creates)
	require.Equal(t, "Workflow change could not be validated for approval: unattended. Nothing changed.", run.executed.ActivationRefusals["call"])
}

// A history recorded before workflowSecretApprovalsChangeID sent workflow
// calls straight to ExecuteTools, and replays so: no preview, no card.
func TestWorkflowEditCallsInAnOldHistoryAreNotPreviewed(t *testing.T) {
	run := runWorkflowEdit(t, names.ToolEditWorkflow, false, true, types.AutomationApprovalPreview{Title: "card", Hash: "h"})
	require.Zero(t, run.previews)
	require.Zero(t, run.creates)
	require.Empty(t, run.executed.ActivationApprovals)
	require.Empty(t, run.executed.ActivationRefusals)
	require.False(t, isActivationCall(names.ToolEditWorkflow), "the old set is unchanged")
}
