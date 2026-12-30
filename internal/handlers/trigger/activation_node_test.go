// Copyright (c) 2026 Reliant Labs
package trigger

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/triggertools"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	activities "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
	activitytypes "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// nodeToolExecutor runs the real trigger tools, as the worker's executor does.
type nodeToolExecutor struct{ tools map[string]tools.Tool }

func (e nodeToolExecutor) ExecuteTool(ctx context.Context, req *toolexec.ToolRequest) (*toolexec.ToolResult, error) {
	resp, err := e.tools[req.ToolName].Run(rctx.NewToolContext(ctx, req.ChatID, req.Thread, nil, nil), tools.ToolCall{
		ID: req.ToolCallID, Name: req.ToolName, Input: req.ToolInput,
	})
	if err != nil {
		return nil, err
	}
	return &toolexec.ToolResult{Success: !resp.IsError, IsError: resp.IsError, Content: resp.Content, Metadata: resp.Metadata}, nil
}
func (e nodeToolExecutor) Close() error { return nil }

// A workflow finds its own activation and changes it with invoke_tool nodes of
// an unattended run: a params change applies with no card and is recorded
// against the run's chat and node, a widening change is refused, and a pause
// applies. The next run's same node runs again rather than answering with the
// first run's result.
func TestInvokeToolNodes_ManageTheWorkflowsOwnActivation(t *testing.T) {
	testkit.Slow(t, "DB-backed invoke_tool activation management")
	env := setupTriggerTest(t)
	// A control plane holds the GitHub App, so both acting identities are valid.
	env.svc.deps.ControlPlane = &fakeControlPlaneClient{}
	env.saveWorkflow(t, "triage", declaringWorkflowYAML)
	machine := env.daemonID
	message := "Run nightly checks"
	create := tools.ActivationParams{Name: "nightly", Workflow: "triage", WorkflowTrigger: "nightly", ProjectID: env.projectID, MachineID: &machine, Message: &message, Params: map[string]any{"mode": "slow"}}
	preview, err := env.svc.PrepareActivation(env.ctx, env.userID, tools.ToolCreateTriggerActivation, create)
	require.NoError(t, err)
	created, err := env.svc.ManageActivation(env.ctx, env.userID, tools.ToolCreateTriggerActivation, create, preview.Hash)
	require.NoError(t, err)
	stored, err := store.GetTrigger(env.ctx, env.repo.ORM(), created.ID)
	require.NoError(t, err)
	_, other := flipIdentity(string(stored.ActingIdentity.OrOwner()))

	chatID := uuid.NewString()
	require.NoError(t, rowreads.Of(env.repo).CreateChat(env.ctx, &db.Chat{ID: chatID, ProjectID: env.projectID, UserID: env.userID}))
	listTool := tools.NewListTriggersTool(tools.WithChats(env.repo), triggertools.New(env.svc))
	executor := nodeToolExecutor{tools: map[string]tools.Tool{
		tools.ToolUpdateTriggerActivation: tools.NewActivationTool(tools.WithChats(env.repo), env.svc, tools.ToolUpdateTriggerActivation),
		tools.ToolPauseTrigger:            tools.NewActivationTool(tools.WithChats(env.repo), env.svc, tools.ToolPauseTrigger),
		tools.ListTriggersToolName:        listTool,
	}}
	a := activities.NewInvokeToolActivityWithDeps(activities.ExecuteToolsDeps{
		Store: catalogpintest.Repo(t, env.repo), Rows: activities.NewWorkspaceRows(env.repo.ORM()), ToolCalls: activities.NewToolCalls(env.repo.ORM()),
		ToolExecutor: executor, Preemption: store.NewAgentMessageExtStore(env.repo.ORM()),
	})
	var suite temporaltest.WorkflowTestSuite
	activityEnv := suite.NewTestActivityEnvironment()
	activityEnv.RegisterActivity(a.Execute)
	invoke := func(runID, step, tool string, params map[string]any) *reliantv1.InvokeToolOutput {
		t.Helper()
		values := map[string]*structpb.Value{}
		for name, value := range params {
			v, err := structpb.NewValue(value)
			require.NoError(t, err)
			values[name] = v
		}
		future, err := activityEnv.ExecuteActivity(a.Execute, activities.ActivityInput{
			Runtime: activities.RuntimeContext{ChatID: chatID, Thread: chatID, WorkflowID: chatID, StepID: step, Unattended: true, Telemetry: &activitytypes.RunTelemetry{RunID: runID}},
			Node: &reliantv1.Node{Id: step, Type: "invoke_tool", Args: &reliantv1.Node_InvokeTool{InvokeTool: &reliantv1.InvokeToolArgs{
				Tool:   &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: tool}},
				Params: values,
			}}},
		})
		require.NoError(t, err)
		var out reliantv1.InvokeToolOutput
		require.NoError(t, future.Get(&out))
		return &out
	}
	found := func(out *reliantv1.InvokeToolOutput) map[string]any {
		t.Helper()
		require.False(t, out.IsError, out.Content)
		data := out.Data.AsMap()
		require.Equal(t, "", data["next_page_token"])
		items, ok := data["triggers"].([]any)
		require.True(t, ok, "%v", data)
		require.Len(t, items, 1)
		return items[0].(map[string]any)
	}

	item := found(invoke("run-1", "find", tools.ListTriggersToolName, map[string]any{"workflow": "triage"}))
	require.Equal(t, map[string]any{
		"id": created.ID, "name": "nightly", "workflow": "triage", "workflow_trigger": "nightly",
		"enabled": true, "project_id": env.projectID, "params": map[string]any{"mode": "slow"},
		"schedule": map[string]any{"cron": []any{"0 9 * * *"}, "timezone": "America/New_York"}, "has_own_schedule": false,
	}, item)

	none := invoke("run-1", "find_other", tools.ListTriggersToolName, map[string]any{"workflow": "nothing-runs-this"})
	require.False(t, none.IsError, none.Content)
	require.Equal(t, map[string]any{"triggers": []any{}, "next_page_token": ""}, none.Data.AsMap())

	changed := invoke("run-1", "tune", tools.ToolUpdateTriggerActivation, map[string]any{"trigger_id": created.ID, "params": map[string]any{"mode": "fast"}})
	require.False(t, changed.IsError, changed.Content)
	require.Equal(t, map[string]any{"mode": "fast"}, changed.Data.AsMap()["params"])
	require.Equal(t, created.ID, changed.Data.AsMap()["id"])
	history, err := store.TriggerChanges(env.ctx, env.repo.ORM(), env.userID, created.ID)
	require.NoError(t, err)
	require.Equal(t, "update", history[0].Operation)
	require.Equal(t, "auto:on_capability_change", history[0].Approval)
	require.Equal(t, chatID, history[0].ChatID)
	require.Equal(t, chatID, history[0].RunID)
	require.Equal(t, chatID+":run-1:tune", history[0].ToolCallID)

	widened := invoke("run-1", "widen", tools.ToolUpdateTriggerActivation, map[string]any{"trigger_id": created.ID, "acting_identity": other})
	require.True(t, widened.IsError)
	require.Equal(t, automationpolicy.Refusal(), widened.Content)
	after, err := store.GetTrigger(env.ctx, env.repo.ORM(), created.ID)
	require.NoError(t, err)
	require.Equal(t, stored.ActingIdentity, after.ActingIdentity, "refused, never applied")

	paused := invoke("run-1", "stop", tools.ToolPauseTrigger, map[string]any{"trigger_id": created.ID})
	require.False(t, paused.IsError, paused.Content)
	require.Equal(t, false, paused.Data.AsMap()["enabled"])

	// The chat's next run: the same node reads the current state.
	item = found(invoke("run-2", "find", tools.ListTriggersToolName, map[string]any{"workflow": "triage"}))
	require.Equal(t, false, item["enabled"])
	require.Equal(t, map[string]any{"mode": "fast"}, item["params"])
}
