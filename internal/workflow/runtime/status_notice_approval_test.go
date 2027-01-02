// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/workflow"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

type statusNoticeRun struct {
	mu       sync.Mutex
	previews []types.AutomationApprovalInput
	created  map[string]map[string]interface{} // by tool call id
	executed types.RuntimeContext
}

// runStatusNoticeTurn runs a turn of calls, answering each card with
// decide(call id).
func runStatusNoticeTurn(t *testing.T, unattended, oldHistory bool, calls []*pb.ToolCallMsg, decide func(id string) map[string]interface{}) *statusNoticeRun {
	t.Helper()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	if oldHistory {
		env.OnGetVersion(statusNoticeApprovalsChangeID, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	}
	run := &statusNoticeRun{created: map[string]map[string]interface{}{}}
	env.RegisterActivityWithOptions(func(_ context.Context, in types.AutomationApprovalInput) (types.AutomationApprovalPreview, error) {
		run.mu.Lock()
		defer run.mu.Unlock()
		run.previews = append(run.previews, in)
		preview := types.AutomationApprovalPreview{Title: "Send it?", Hash: "hash-" + in.ToolCallID}
		if in.ToolName == names.ToolManageStatusNotice {
			preview.StatusNotice = &core.StatusNoticeCard{Environment: "prod", GrantRequestJSON: `{"incidentId":"si_1"}`}
		}
		return preview, nil
	}, activity.RegisterOptions{Name: "AutomationApprovalPreview"})
	env.RegisterActivityWithOptions(func(_ context.Context, in map[string]interface{}) (map[string]interface{}, error) {
		run.mu.Lock()
		defer run.mu.Unlock()
		id, _ := in["tool_call_id"].(string)
		run.created[id] = in
		return map[string]interface{}{"approval_id": "approval-" + id}, nil
	}, activity.RegisterOptions{Name: "ApprovalCreate"})
	env.RegisterActivityWithOptions(func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{"success": true}, nil
	}, activity.RegisterOptions{Name: "ApprovalResolve"})
	env.RegisterActivityWithOptions(func(_ context.Context, in types.ActivityInput) (map[string]interface{}, error) {
		run.executed = in.Runtime
		return map[string]interface{}{}, nil
	}, activity.RegisterOptions{Name: "ExecuteTools"})
	if decide != nil {
		env.RegisterDelayedCallback(func() {
			for _, call := range calls {
				env.SignalWorkflow("signal.approval.approval-"+call.Id, decide(call.Id))
			}
		}, time.Second)
	}
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ac := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
		node := &pb.Node{Args: &pb.Node_ExecuteTools{ExecuteTools: &pb.ExecuteToolsArgs{
			Capabilities:      &pb.ToolCapabilities{Offered: []string{names.ToolManageStatusNotice, names.ToolSendGtmEmail}},
			ResolvedToolCalls: calls,
		}}}
		rtx := types.RuntimeContext{ChatID: "chat", Thread: "sub-thread", UserJWT: "jwt", Attribution: &types.RunAttribution{OrgID: "org", RunID: "root-run"}}
		return executeWithActivationApprovals(ctx, ac, rtx, node, unattended).Get(ctx, nil)
	})
	require.NoError(t, env.GetWorkflowError())
	return run
}

func publishNoticeCall(id string) *pb.ToolCallMsg {
	return &pb.ToolCallMsg{Id: id, Name: names.ToolManageStatusNotice, Input: `{"action":"publish"}`}
}

func approvedWithGrant(string) map[string]interface{} {
	return map[string]interface{}{"status": "approved", "status_notice_grant_id": "grant-1"}
}

func TestStatusNoticeCardRecordsItsGrantForThatCall(t *testing.T) {
	run := runStatusNoticeTurn(t, false, false, []*pb.ToolCallMsg{publishNoticeCall("call")}, approvedWithGrant)
	require.Len(t, run.previews, 1)
	require.Equal(t, "root-run", run.previews[0].RunID, "the root run's, whatever thread calls")
	require.Equal(t, "jwt", run.previews[0].UserJWT)
	card := run.created["call"]
	require.NotNil(t, card["status_notice"])
	require.Contains(t, card["body_markdown"], "update Reliant")
	require.Equal(t, map[string]string{"call": "grant-1"}, run.executed.StatusNoticeGrants)
	require.Equal(t, "hash-call", run.executed.ActivationApprovals["call"])
	require.Empty(t, run.executed.ActivationRefusals)
}

func TestStatusNoticeCardWithoutAGrantOrDeniedDoesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		decision map[string]interface{}
		want     string
	}{
		"approved without a grant": {map[string]interface{}{"status": "approved"}, "without the person's grant"},
		"denied":                   {map[string]interface{}{"status": "denied"}, "did not approve manage_status_notice"},
		"nobody answered":          {map[string]interface{}{"status": "timeout"}, "expired"},
	} {
		run := runStatusNoticeTurn(t, false, false, []*pb.ToolCallMsg{publishNoticeCall("call")}, func(string) map[string]interface{} { return tc.decision })
		require.Empty(t, run.executed.StatusNoticeGrants, name)
		require.Empty(t, run.executed.ActivationApprovals, name)
		require.Contains(t, run.executed.ActivationRefusals["call"], tc.want, name)
	}
}

// The turn's other cards are one decision; a status notice card is not part
// of it.
func TestStatusNoticeCardIsNeverInABatch(t *testing.T) {
	calls := []*pb.ToolCallMsg{
		{Id: "a", Name: names.ToolSendGtmEmail, Input: `{}`}, publishNoticeCall("n"),
		{Id: "b", Name: names.ToolSendGtmEmail, Input: `{}`}, publishNoticeCall("m"),
	}
	run := runStatusNoticeTurn(t, false, false, calls, approvedWithGrant)
	require.NotEmpty(t, run.created["a"]["batch_id"])
	require.Equal(t, run.created["a"]["batch_id"], run.created["b"]["batch_id"])
	require.NotContains(t, run.created["n"], "batch_id")
	require.NotContains(t, run.created["m"], "batch_id")
	require.Equal(t, map[string]string{"n": "grant-1", "m": "grant-1"}, run.executed.StatusNoticeGrants, "no grant reaches another card's call")
}

func TestStatusNoticeUnattendedRaisesNoCard(t *testing.T) {
	run := runStatusNoticeTurn(t, true, false, []*pb.ToolCallMsg{publishNoticeCall("call")}, nil)
	require.Empty(t, run.created)
	require.Contains(t, run.executed.ActivationRefusals["call"], "unattended run")
}

// A history recorded before the card sent the call straight to ExecuteTools.
func TestStatusNoticeCallInAnOldHistoryIsNotPreviewed(t *testing.T) {
	run := runStatusNoticeTurn(t, false, true, []*pb.ToolCallMsg{publishNoticeCall("call")}, nil)
	require.Empty(t, run.previews)
	require.Empty(t, run.created)
	require.Empty(t, run.executed.StatusNoticeGrants)
}
