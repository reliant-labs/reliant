// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/proto"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// A standing approval (the owner's approvals setting is skip_all) adds no
// workflow command and has no version marker: only the preview's result and
// ApprovalCreate's input and result differ. These tests record real histories
// and replay them, in both directions of a rollout.

var ownersStanding = &core.StandingApproval{Setting: "automation.approvals", Value: "skip_all", UserID: "owner"}

// recordStandingProbe runs approvalProbe for run_with_secrets, whose ticket
// needs the approval's id as well as its hash, with a preview the setting
// approves. It returns what ExecuteTools was told and the history. No signal
// is ever sent.
func recordStandingProbe(t *testing.T, s *canProbeServer, queue string) (map[string]string, *historypb.History) {
	t.Helper()
	w := worker.New(s.client, queue, temporaltest.WorkerOptions(worker.Options{}))
	w.RegisterWorkflowWithOptions(approvalProbe(connectionProposalsEnabled), workflow.RegisterOptions{Name: approvalProbeWorkflowName})
	w.RegisterActivityWithOptions(func(context.Context, types.AutomationApprovalInput) (types.AutomationApprovalPreview, error) {
		return types.AutomationApprovalPreview{Hash: "hash", Title: "Run a command with 1 stored secret?", Kind: types.PreviewKindSecretUse, SecretUse: &core.SecretUse{Argv: []string{"x"}}, StandingApproval: ownersStanding}, nil
	}, activity.RegisterOptions{Name: "AutomationApprovalPreview"})
	w.RegisterActivityWithOptions(func(_ context.Context, in map[string]interface{}) (map[string]interface{}, error) {
		if in["standing_approval"] == nil {
			return map[string]interface{}{"approval_id": "approval"}, nil
		}
		return map[string]interface{}{"approval_id": "approval", "already_resolved": true, "status": "approved", "action_taken": "skip_all"}, nil
	}, activity.RegisterOptions{Name: "ApprovalCreate"})
	w.RegisterActivityWithOptions(func(_ context.Context, in types.ActivityInput) (map[string]string, error) {
		return map[string]string{
			"approval":    in.Runtime.ActivationApprovals["call"],
			"approval_id": in.Runtime.ApprovalIDs["call"],
			"refusal":     in.Runtime.ActivationRefusals["call"],
		}, nil
	}, activity.RegisterOptions{Name: "ExecuteTools"})
	require.NoError(t, w.Start())
	defer w.Stop()
	run, err := s.client.ExecuteWorkflow(context.Background(), client.StartWorkflowOptions{
		ID: queue, TaskQueue: queue, WorkflowExecutionTimeout: time.Minute,
	}, approvalProbeWorkflowName, names.ToolRunWithSecrets)
	require.NoError(t, err)
	var out map[string]string
	require.NoError(t, run.Get(context.Background(), &out))
	return out, s.history(run.GetID(), run.GetRunID())
}

// withoutStanding is h as a worker that predates StandingApproval reads it:
// the preview's unknown field is dropped.
func withoutStanding(t *testing.T, h *historypb.History) *historypb.History {
	t.Helper()
	old := proto.Clone(h).(*historypb.History)
	dropped := 0
	for _, ev := range old.Events {
		for _, p := range ev.GetActivityTaskCompletedEventAttributes().GetResult().GetPayloads() {
			var fields map[string]json.RawMessage
			if json.Unmarshal(p.Data, &fields) != nil || fields["StandingApproval"] == nil {
				continue
			}
			delete(fields, "StandingApproval")
			var err error
			p.Data, err = json.Marshal(fields)
			require.NoError(t, err)
			dropped++
		}
	}
	require.Equal(t, 1, dropped, "the preview carried the standing approval")
	return old
}

func TestStandingApprovalReplaysWithoutAVersionMarker(t *testing.T) {
	s := startCANProbeServer(t)

	// Recorded before the change: a preview with no standing approval, and a
	// card a person approved.
	_, before := recordApprovalProbe(t, s, connectionProposalsEnabled, "standing-before", names.ToolDeleteTrigger, map[string]interface{}{"status": "approved"})
	require.NoError(t, replayApprovalProbe(before, connectionProposalsEnabled), "an old history replays through the current code")

	// Recorded by the current code: the call runs with the approval's hash and
	// id, and nobody was waited for.
	out, current := recordStandingProbe(t, s, "standing-current")
	require.Equal(t, map[string]string{"approval": "hash", "approval_id": "approval", "refusal": ""}, out)
	for _, ev := range current.Events {
		require.NotEqual(t, enumspb.EVENT_TYPE_TIMER_STARTED, ev.EventType, "no wait for a decision")
		if a := ev.GetMarkerRecordedEventAttributes(); a != nil {
			for _, p := range a.GetDetails()["change-id"].GetPayloads() {
				require.NotContains(t, string(p.Data), "standing", "no version marker of its own")
			}
		}
	}
	require.NoError(t, replayApprovalProbe(current, connectionProposalsEnabled))
	require.NoError(t, replayApprovalProbe(withoutStanding(t, current), connectionProposalsEnabled), "a worker that predates the field replays it too")
}

// In a turn that mixes them, a standing approval is recorded on its own and
// joins no batch: the person is asked for the other cards alone.
func TestStandingApprovalLeavesTheTurnsOtherCardsToThePerson(t *testing.T) {
	for name, tc := range map[string]struct {
		cards []string
		batch bool
	}{
		"one card beside it":  {[]string{"b"}, false},
		"two cards beside it": {[]string{"b", "c"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			var mu sync.Mutex
			created := map[string]map[string]interface{}{}
			var executed types.RuntimeContext
			env.RegisterActivityWithOptions(func(_ context.Context, in types.AutomationApprovalInput) (types.AutomationApprovalPreview, error) {
				out := types.AutomationApprovalPreview{Hash: "hash-" + in.ToolCallID, Title: "Approval: " + in.ToolCallID}
				if in.ToolCallID == "a" {
					out.StandingApproval = ownersStanding
				}
				return out, nil
			}, activity.RegisterOptions{Name: "AutomationApprovalPreview"})
			env.RegisterActivityWithOptions(func(_ context.Context, in map[string]interface{}) (map[string]interface{}, error) {
				mu.Lock()
				defer mu.Unlock()
				id := in["tool_call_id"].(string)
				created[id] = in
				if in["standing_approval"] != nil {
					return map[string]interface{}{"approval_id": "approval-" + id, "already_resolved": true, "status": "approved", "action_taken": "skip_all"}, nil
				}
				return map[string]interface{}{"approval_id": "approval-" + id}, nil
			}, activity.RegisterOptions{Name: "ApprovalCreate"})
			env.RegisterActivityWithOptions(func(_ context.Context, in types.ActivityInput) (map[string]interface{}, error) {
				executed = in.Runtime
				return map[string]interface{}{}, nil
			}, activity.RegisterOptions{Name: "ExecuteTools"})
			env.RegisterDelayedCallback(func() {
				for _, id := range tc.cards {
					env.SignalWorkflow("signal.approval.approval-"+id, map[string]interface{}{"status": "denied"})
				}
			}, time.Second)
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				ac := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
				calls := []*pb.ToolCallMsg{{Id: "a", Name: names.ToolDeleteTrigger, Input: `{}`}}
				for _, id := range tc.cards {
					calls = append(calls, &pb.ToolCallMsg{Id: id, Name: names.ToolEnableTrigger, Input: `{}`})
				}
				node := &pb.Node{Args: &pb.Node_ExecuteTools{ExecuteTools: &pb.ExecuteToolsArgs{
					Capabilities:      &pb.ToolCapabilities{Offered: []string{names.ToolDeleteTrigger, names.ToolEnableTrigger}},
					ResolvedToolCalls: calls,
				}}}
				return executeWithActivationApprovals(ctx, ac, types.RuntimeContext{ChatID: "chat", Thread: "thread"}, node, false).Get(ctx, nil)
			})
			require.NoError(t, env.GetWorkflowError())
			require.Len(t, created, 1+len(tc.cards))
			require.Equal(t, map[string]interface{}{"setting": "automation.approvals", "value": "skip_all", "user_id": "owner"}, created["a"]["standing_approval"])
			require.Nil(t, created["a"]["batch_id"])
			for _, id := range tc.cards {
				require.Nil(t, created[id]["standing_approval"])
				require.Equal(t, tc.batch, created[id]["batch_id"] != nil)
			}
			require.Equal(t, map[string]string{"a": "hash-a"}, executed.ActivationApprovals, "a denied card is not covered by its neighbour's approval")
			require.Len(t, executed.ActivationRefusals, len(tc.cards))
		})
	}
}
