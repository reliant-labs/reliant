package chat

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"

	"github.com/reliant-labs/reliant/internal/db"

	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow"
)

type resetTemporalClient struct {
	*startRecorder
	baseline map[string]interface{}
	rootID   string
	queries  []*client.QueryWorkflowWithOptionsRequest
}

func (c *resetTemporalClient) QueryWorkflowWithOptions(_ context.Context, req *client.QueryWorkflowWithOptionsRequest) (*client.QueryWorkflowWithOptionsResponse, error) {
	c.queries = append(c.queries, req)
	// Inline children have DB identities, not independently queryable Temporal executions.
	if req.WorkflowID != c.rootID {
		return nil, fmt.Errorf("no Temporal execution for %q; only root %q exists", req.WorkflowID, c.rootID)
	}
	if req.QueryType == "get_thread_reset_inputs" {
		return fakeQueryResponse(req, false, encodedInputs{c.baseline}, nil)
	}
	return fakeQueryResponse(req, false, nil, errors.New("query unavailable"))
}

func TestThreadResetUsesThreadBaselineNotRootPreset(t *testing.T) {
	ctx, fx, repo, temporal, service := selectionFixture(t, db.Active())
	before := setSelection(t, ctx, repo, fx.chatID, map[string]any{"mode": "manual"})
	// A real spawned thread must differ from the root: using rootThreadID here
	// cannot distinguish a correct root query from an incorrect child query.
	childID := uuid.NewString()
	require.NotEqual(t, fx.rootThreadID, childID)
	now := time.Now()
	_, err := rowreads.Of(repo).CreateThread(ctx, &db.Thread{
		ID: childID, ChatID: fx.chatID, ParentThreadID: &fx.rootThreadID,
		Origin: db.ThreadOriginSpawn, Status: db.ThreadStatusRunning, CreatedAt: now,
	})
	require.NoError(t, err)
	require.NoError(t, rowreads.WorkflowsOf(repo).CreateWorkflow(ctx, &db.Workflow{
		ID: childID, ChatID: fx.chatID, Thread: childID,
		WorkflowName: "builtin://agent", Status: db.Active(), CreatedAt: now,
	}))
	queryClient := &resetTemporalClient{
		startRecorder: temporal, rootID: fx.rootThreadID,
		baseline: map[string]interface{}{"mode": "plan", "tools": []any{"thread-only"}},
	}
	service.deps.Temporal = queryClient
	req := updateParams(fx.chatID, paramsOf(t, map[string]any{"mode": nil}))
	req.Msg.ThreadId = &childID
	_, err = service.UpdateWorkflowParams(ctx, req)
	require.NoError(t, err)
	require.Len(t, queryClient.queries, 2)
	assert.Equal(t, "get_thread_reset_inputs", queryClient.queries[0].QueryType)
	assert.Equal(t, "get_thread_inputs", queryClient.queries[1].QueryType)
	for _, query := range queryClient.queries {
		assert.Equal(t, fx.rootThreadID, query.WorkflowID)
		assert.Equal(t, []interface{}{childID}, query.Args)
	}
	require.Len(t, temporal.signals, 1)
	assert.Equal(t, fx.rootThreadID, temporal.signals[0].WorkflowID)
	assert.Equal(t, workflow.SignalUpdateWorkflowState, temporal.signals[0].Name)
	assert.Equal(t, map[string]interface{}{"mode": "plan", "__thread": childID, "__reset_keys": []string{"mode"}}, temporal.signals[0].Arg)
	after, err := store.NewChatSelectionExtStore(repo.ORM()).GetChatSelection(ctx, fx.chatID)
	require.NoError(t, err)
	assert.Equal(t, before.Version, after.Version)
	assert.Equal(t, before.Params, after.Params)
}

func TestModeResetUsesPresetAndFreshSendRemovesStoredOverride(t *testing.T) {
	ctx, fx, repo, temporal, service := selectionFixture(t, db.Completed())
	chat, err := store.GetChat(ctx, repo.ORM(), fx.chatID)
	require.NoError(t, err)
	_, err = rowreads.Of(repo).CreatePreset(ctx, &db.Preset{ID: uuid.NewString(), UserID: "test-user", ProjectID: &chat.ProjectID, Name: "Plan default", Slug: "plan-default", Tag: "agent", Params: map[string]interface{}{"mode": "plan"}})
	require.NoError(t, err)
	chat.SelectedPresets = map[string]string{"default": "plan-default"}
	require.NoError(t, rowreads.Of(repo).UpdateChat(ctx, chat))
	setSelection(t, ctx, repo, fx.chatID, map[string]any{"mode": "manual"})
	_, err = service.SendMessage(ctx, sendContinue(fx.chatID, paramsOf(t, map[string]any{"mode": nil})))
	require.NoError(t, err)
	assert.Equal(t, "plan", temporal.lastStart(t).Inputs["mode"])
	stored, err := store.NewChatSelectionExtStore(repo.ORM()).GetChatSelection(ctx, fx.chatID)
	require.NoError(t, err)
	assert.NotContains(t, stored.Params, "mode")
	update, err := service.launcher().BuildStateUpdateForActiveWorkflow(ctx, "test-user", chat, "builtin://agent", nil, paramsOf(t, map[string]any{"mode": nil}))
	require.NoError(t, err)
	assert.Equal(t, map[string]interface{}{"mode": "plan"}, update)
}

func TestModeResetStoresDeletionAndSignalsOnlyConcreteMode(t *testing.T) {
	for _, status := range []db.WorkflowStatus{db.Active(), db.Paused(), db.Completed(), db.Failed()} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			ctx, fx, repo, temporal, service := selectionFixture(t, status)
			setSelection(t, ctx, repo, fx.chatID, map[string]any{"mode": "plan", "model": map[string]any{"id": sonnetOnClaude}, "skills": []any{"test"}})
			response, err := service.UpdateWorkflowParams(ctx, updateParams(fx.chatID, paramsOf(t, map[string]any{"mode": nil})))
			require.NoError(t, err)
			require.NotNil(t, response.Msg.Selection)
			stored := response.Msg.Selection.Params.AsMap()
			assert.NotContains(t, stored, "mode")
			assert.Equal(t, sonnetOnClaude, modelID(t, stored["model"]))
			assert.Equal(t, []any{"test"}, stored["skills"])
			if status == db.Active() || status == db.Paused() {
				require.Len(t, temporal.signals, 1)
				assert.Equal(t, map[string]interface{}{"mode": "auto"}, temporal.signals[0].Arg)
			} else {
				assert.Empty(t, temporal.signals)
			}
			chat, err := store.GetChat(ctx, repo.ORM(), fx.chatID)
			require.NoError(t, err)
			next, err := service.launcher().BuildChatWorkflowInputs(ctx, "test-user", chat, "builtin://agent", chat.SelectedPresets, nil)
			require.NoError(t, err)
			assert.Equal(t, "auto", next["mode"])
		})
	}
}

func TestGroupResetFillsOnlyTouchedGroupAndPreservesItsModel(t *testing.T) {
	ctx, fx, repo, _, service := selectionFixture(t, db.Active())
	chat, err := store.GetChat(ctx, repo.ORM(), fx.chatID)
	require.NoError(t, err)
	update, err := service.launcher().BuildStateUpdateForActiveWorkflow(ctx, "test-user", chat, "builtin://parallel-compete", nil, paramsOf(t, map[string]any{"implementer": map[string]any{"model": map[string]any{"id": sonnetOnClaude}}}))
	require.NoError(t, err)
	require.Len(t, update, 1)
	group := update["implementer"].(map[string]interface{})
	assert.Equal(t, sonnetOnClaude, modelID(t, group["model"]))
	assert.Equal(t, []interface{}{"tag:coding:default"}, group["tools"])
	assert.NotContains(t, update, "model")
	assert.NotContains(t, update, "mode")
}

func TestResumeModeReconciliationPreservesExecutionOwnedInputs(t *testing.T) {
	ctx, fx, repo, _, service := selectionFixture(t, db.Paused())
	setSelection(t, ctx, repo, fx.chatID, map[string]any{"mode": nil})
	chat, err := store.GetChat(ctx, repo.ORM(), fx.chatID)
	require.NoError(t, err)
	update := map[string]interface{}{"mode": "plan", "model": "runtime-model", "tools": []string{"runtime-tool"}, "internal": "kept"}
	require.NoError(t, service.reconcileResumeMode(ctx, "test-user", chat, "builtin://agent", update, nil))
	assert.Equal(t, map[string]interface{}{"mode": "auto", "model": "runtime-model", "tools": []string{"runtime-tool"}, "internal": "kept"}, update)
	update["mode"] = "manual"
	require.NoError(t, service.reconcileResumeMode(ctx, "test-user", chat, "builtin://agent", update, map[string]interface{}{"mode": "manual"}))
	assert.Equal(t, "manual", update["mode"])
}

func TestResumeAfterModeDeletionSignalsDefaultBeforeWake(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprint(failed), func(t *testing.T) {
			status, temporalStatus := db.Paused(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING
			if failed {
				status, temporalStatus = db.Failed(), enums.WORKFLOW_EXECUTION_STATUS_TERMINATED
			}
			ctx, fx, repo, temporal, service := carryFixture(t, status, temporalStatus, sonnetOnClaude)
			temporal.runInputs["mode"] = "plan"
			setSelection(t, ctx, repo, fx.chatID, map[string]any{"mode": nil})
			_, err := service.SendMessage(ctx, sendContinue(fx.chatID, nil))
			require.NoError(t, err)
			updated := false
			for _, signal := range temporal.signals {
				if signal.Name == workflow.SignalUpdateWorkflowState {
					values := signal.Arg.(map[string]interface{})
					if mode, ok := values["mode"]; ok {
						assert.Equal(t, "auto", mode)
						updated = true
					}
				}
				if signal.Name == workflow.SignalResume {
					require.True(t, updated, "default must arrive before resume")
				}
			}
			require.True(t, updated)
		})
	}
}

func TestThreadConcreteGroupRemainsCompatibleWithOldWorker(t *testing.T) {
	ctx, fx, repo, _, service := selectionFixture(t, db.Active())
	chat, err := store.GetChat(ctx, repo.ORM(), fx.chatID)
	require.NoError(t, err)
	params := paramsOf(t, map[string]any{"implementer": map[string]any{"model": map[string]any{"id": sonnetOnClaude}}})
	resolved, err := service.resolveThreadResetParams(ctx, "test-user", chat, "builtin://parallel-compete", fx.rootThreadID, fx.rootThreadID, params)
	require.NoError(t, err)
	assert.Equal(t, params, resolved)
}

func TestThreadResetWithoutBaselineFailsWithoutMutation(t *testing.T) {
	ctx, fx, repo, temporal, service := selectionFixture(t, db.Active())
	before := setSelection(t, ctx, repo, fx.chatID, map[string]any{"mode": "plan"})
	req := updateParams(fx.chatID, paramsOf(t, map[string]any{"mode": nil}))
	req.Msg.ThreadId = &fx.rootThreadID
	_, err := service.UpdateWorkflowParams(ctx, req)
	require.Error(t, err)
	assert.Empty(t, temporal.signals)
	after, err := store.NewChatSelectionExtStore(repo.ORM()).GetChatSelection(ctx, fx.chatID)
	require.NoError(t, err)
	assert.Equal(t, before.Version, after.Version)
	assert.Equal(t, "plan", after.Params["mode"])
}
