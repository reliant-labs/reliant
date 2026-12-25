package runtime

import (
	"context"
	"testing"
	"time"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/workflow"
)

// secretUseRun is one turn with a single run_with_secrets call.
type secretUseRun struct {
	previews, creates int
	preview           types.AutomationApprovalInput
	created           map[string]interface{}
	executed          types.RuntimeContext
}

func runSecretUse(t *testing.T, unattended, oldHistory bool, decision map[string]interface{}, preview types.AutomationApprovalPreview) secretUseRun {
	t.Helper()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	if oldHistory {
		env.OnGetVersion(secretUseApprovalsChangeID, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	}
	var run secretUseRun
	env.RegisterActivityWithOptions(func(_ context.Context, in types.AutomationApprovalInput) (types.AutomationApprovalPreview, error) {
		run.previews++
		run.preview = in
		return preview, nil
	}, activity.RegisterOptions{Name: "AutomationApprovalPreview"})
	env.RegisterActivityWithOptions(func(_ context.Context, in map[string]interface{}) (map[string]interface{}, error) {
		run.creates++
		run.created = in
		return map[string]interface{}{"approval_id": "approval-7"}, nil
	}, activity.RegisterOptions{Name: "ApprovalCreate"})
	env.RegisterActivityWithOptions(func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{"success": true}, nil
	}, activity.RegisterOptions{Name: "ApprovalResolve"})
	env.RegisterActivityWithOptions(func(_ context.Context, in types.ActivityInput) (map[string]interface{}, error) {
		run.executed = in.Runtime
		return map[string]interface{}{}, nil
	}, activity.RegisterOptions{Name: "ExecuteTools"})
	if decision != nil {
		env.RegisterDelayedCallback(func() {
			env.SignalWorkflow("signal.approval.approval-7", decision)
		}, time.Second)
	}
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ac := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
		node := &pb.Node{Args: &pb.Node_ExecuteTools{ExecuteTools: &pb.ExecuteToolsArgs{
			Capabilities:      &pb.ToolCapabilities{Offered: []string{names.ToolRunWithSecrets}},
			ResolvedToolCalls: []*pb.ToolCallMsg{{Id: "call", Name: names.ToolRunWithSecrets, Input: `{"argv":["x"]}`}},
		}}}
		rtx := types.RuntimeContext{ChatID: "chat", Thread: "thread", DaemonSelector: &types.DaemonSelector{ID: "daemon-1"}}
		return executeWithActivationApprovals(ctx, ac, rtx, node, unattended).Get(ctx, nil)
	})
	require.NoError(t, env.GetWorkflowError())
	return run
}

func secretUsePreview() types.AutomationApprovalPreview {
	return types.AutomationApprovalPreview{
		Title: "Run a command on laptop with 1 stored secret?", Hash: "secret_use:v1:abc",
		Kind:         types.PreviewKindSecretUse,
		SecretUse:    &core.SecretUse{Argv: []string{"x"}, DaemonID: "daemon-1", Secrets: []core.SecretUseRef{{EnvVar: "T", EnvironmentID: "env", Name: "T", Version: 3}}},
		BodyMarkdown: "**Run this command?**",
	}
}

// A run_with_secrets call raises a secret_use card with Run once / Deny and
// its typed payload; approving it binds the call to the hash and records the
// approval id its ticket is bound to.
func TestSecretUseCallRaisesItsCardAndRecordsTheApproval(t *testing.T) {
	preview := secretUsePreview()
	run := runSecretUse(t, false, false, map[string]interface{}{"status": "approved", "action_taken": types.SecretUseOptionRunOnce}, preview)
	require.Equal(t, 1, run.previews)
	require.Equal(t, &types.DaemonSelector{ID: "daemon-1"}, run.preview.DaemonSelector, "the preview reaches the run's machine")
	require.Equal(t, 1, run.creates)
	require.NotNil(t, run.created["secret_use"])
	require.Equal(t, "**Run this command?**", run.created["body_markdown"])
	opts, _ := run.created["options"].([]interface{})
	require.Len(t, opts, 2)
	require.Equal(t, types.SecretUseOptionRunOnce, opts[0].(map[string]interface{})["value"])
	require.Equal(t, true, opts[1].(map[string]interface{})["denies"])

	require.Equal(t, preview.Hash, run.executed.ActivationApprovals["call"])
	require.Equal(t, "approval-7", run.executed.ApprovalIDs["call"])
	require.Empty(t, run.executed.ActivationRefusals)

	run = runSecretUse(t, false, false, map[string]interface{}{"status": "denied", "action_taken": types.SecretUseOptionDeny}, preview)
	require.Empty(t, run.executed.ActivationApprovals)
	require.Empty(t, run.executed.ApprovalIDs)
	require.Contains(t, run.executed.ActivationRefusals["call"], "did not approve run_with_secrets")
}

// Only a person's denial is reported as one. A card nobody answered expires
// and says so, and one closed any other way says that (2026-12-23: two
// expired cards told the agent the owner had declined).
func TestSecretUseCardOutcomesAreDistinct(t *testing.T) {
	const declined = "did not approve"
	for _, tc := range []struct {
		name     string
		decision map[string]interface{}
		want     string
		denied   bool
	}{
		{"denied", map[string]interface{}{"status": "denied", "action_taken": types.SecretUseOptionDeny}, declined, true},
		{"nobody answered", nil, "expired: nobody answered it within 1 hour", false},
		{"cancelled", map[string]interface{}{"status": "cancelled"}, "closed before anyone answered it", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := runSecretUse(t, false, false, tc.decision, secretUsePreview())
			require.Equal(t, 1, run.creates)
			require.Empty(t, run.executed.ActivationApprovals)
			require.Empty(t, run.executed.ApprovalIDs)
			refusal := run.executed.ActivationRefusals["call"]
			require.Contains(t, refusal, tc.want)
			require.Contains(t, refusal, "run_with_secrets")
			if !tc.denied {
				require.NotContains(t, refusal, declined)
				require.Contains(t, refusal, "The user did not decline it")
			}
		})
	}
}

// An unattended run never raises the card.
func TestSecretUseCallUnattendedRaisesNoCard(t *testing.T) {
	run := runSecretUse(t, true, false, nil, types.AutomationApprovalPreview{Refusal: "unattended: run_with_secrets needs a person to approve each use; nothing ran."})
	require.Equal(t, 1, run.previews)
	require.True(t, run.preview.Unattended)
	require.Zero(t, run.creates)
	require.Equal(t, "unattended: run_with_secrets needs a person to approve each use; nothing ran.", run.executed.ActivationRefusals["call"])

	run = runSecretUse(t, true, false, nil, secretUsePreview())
	require.Zero(t, run.creates, "even a preview that offered a card is not raised unattended")
	require.NotEmpty(t, run.executed.ActivationRefusals["call"])
}

// A secret_use preview without its card is refused, never raised as a
// generic approval.
func TestSecretUsePreviewWithoutACardIsRefused(t *testing.T) {
	preview := secretUsePreview()
	preview.SecretUse = nil
	run := runSecretUse(t, false, false, nil, preview)
	require.Zero(t, run.creates)
	require.Equal(t, missingSecretUseRefusal, run.executed.ActivationRefusals["call"])
}

// A history recorded before secretUseApprovalsChangeID replays with the call
// going straight to ExecuteTools: no preview, no card.
func TestSecretUseCallInAnOldHistoryIsNotPreviewed(t *testing.T) {
	run := runSecretUse(t, false, true, nil, secretUsePreview())
	require.Zero(t, run.previews)
	require.Zero(t, run.creates)
	require.Empty(t, run.executed.ActivationApprovals)
	require.False(t, isActivationCall(names.ToolRunWithSecrets), "gated by its own change id, not the activation set")
}
