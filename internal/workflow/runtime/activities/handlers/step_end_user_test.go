// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/temporal"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	activitytypes "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// A step of an end user's run calls only what such a run may, refusing before
// anything runs, and as the definition's error.
func TestStepsRefuseWhatAnEndUsersRunMayNot(t *testing.T) {
	t.Parallel()

	written := &activitytypes.WrittenConfig{Call: true}
	refusal := func(t *testing.T, err error) string {
		t.Helper()
		var appErr *temporal.ApplicationError
		require.True(t, errors.As(err, &appErr), "want a temporal application error, got %v", err)
		assert.Equal(t, activitytypes.StepConfigFailedErrType, appErr.Type())
		assert.True(t, appErr.NonRetryable())
		return appErr.Message()
	}

	invoke := func(tool string, w *activitytypes.WrittenConfig) error {
		activity := &InvokeToolActivity{}
		_, err := activity.Execute(context.Background(), ActivityInput{
			Runtime: activitytypes.RuntimeContext{StepID: "s", EndUserRun: true, Written: w},
			Node: &reliantv1.Node{Id: "s", Type: "invoke_tool", Args: &reliantv1.Node_InvokeTool{InvokeTool: &reliantv1.InvokeToolArgs{
				Tool: &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: tool}},
			}}},
		})
		return err
	}
	// list_runs is of the named class: the workflow must have written it.
	assert.Contains(t, refusal(t, invoke("list_runs", nil)), "exact name")
	assert.Contains(t, refusal(t, invoke("list_runs", &activitytypes.WrittenConfig{})), "exact name")

	action := func(uses string, w *activitytypes.WrittenConfig) error {
		activity := NewActionActivity(nil)
		_, err := activity.Execute(context.Background(), ActivityInput{
			Runtime: activitytypes.RuntimeContext{StepID: "s", EndUserRun: true, Written: w},
			Node: &reliantv1.Node{Id: "s", Type: "action", Args: &reliantv1.Node_Action{Action: &reliantv1.ActionArgs{
				Uses: &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: uses}},
			}}},
		})
		return err
	}
	assert.Contains(t, refusal(t, action("reliant/pr.next@1", written)), "not available in an end user's run")
	assert.Contains(t, refusal(t, action("github/issue.get@1", nil)), "exact name")
	unfixed := &activitytypes.WrittenConfig{Call: true, Unwritten: []string{"repo"}}
	assert.Contains(t, refusal(t, action("github/issue.create@1", unfixed)), "owner, repo")
}

// Tool calls that no turn of an end user's run made carry no set of its own:
// only what needs no name from the workflow runs.
func TestExecuteTools_AnEndUsersRunChecksCallsNoTurnMade(t *testing.T) {
	t.Parallel()

	f := setupNoMachineFixture(t, true)
	f.offeredTools(t, []string{tools.ToolListRuns, tools.ToolFetch}, nil)
	require.NotNil(t, f.caps)

	for name, caps := range map[string]*reliantv1.ToolCapabilities{
		"no set":                nil,
		"a set of no such turn": f.caps.Proto(),
	} {
		t.Run(name, func(t *testing.T) {
			executor := newMockToolExecutor()
			activity := NewExecuteToolsActivity(ExecuteToolsDeps{Store: rowreads.WithRepo(f.h.Repo()), Rows: workspaceRowsOf(f.h.Repo()), ToolCalls: toolCallsOf(f.h.Repo()), ToolExecutor: executor, Preemption: store.NewAgentMessageExtStore(f.h.Repo().ORM())})
			fetch, list := "call-fetch-"+uuid.NewString(), "call-list-"+uuid.NewString()
			input := ExecuteToolsInput{
				ChatID: f.chat.ID, Thread: f.chat.ID, Capabilities: caps,
				ToolCalls: []message.ToolCall{
					{ID: fetch, Name: tools.ToolFetch, Input: `{"url":"https://example.com","format":"text"}`},
					{ID: list, Name: tools.ToolListRuns, Input: `{}`},
				},
			}.V3()
			input.Runtime.EndUserRun = true

			var output ExecuteToolsOutput
			require.NoError(t, f.h.ExecuteActivity(activity.Execute, input, &output))

			results := output.GetToolResults()
			require.Len(t, results, 2)
			assert.False(t, results[0].GetIsError(), "%s", results[0].GetContent())
			assert.True(t, results[1].GetIsError())
			assert.Contains(t, results[1].GetContent(), "exact name")
			assert.Equal(t, 1, executor.GetExecutionCount(fetch))
			assert.Zero(t, executor.GetExecutionCount(list))
		})
	}
}

// A call may not set a parameter that only the workflow may, also on a tool
// the node gives.
func TestExecuteTools_AnEndUsersRunLeavesTheWorkflowsParametersToIt(t *testing.T) {
	t.Parallel()

	const name = "sentry__issue_update"
	caps := tools.ResolveCapabilities(tools.CapabilityInputs{
		Access:             tools.ResolveToolAccess([]string{name}, nil, nil),
		Permission:         tools.PermissionOrchestrator,
		UsableIntegrations: map[string]bool{"sentry": true},
		EndUserRun:         true,
		Written:            []string{name},
	})
	require.True(t, caps.Offers(name))

	f := setupNoMachineFixture(t, true)
	executor := newMockToolExecutor()
	activity := NewExecuteToolsActivity(ExecuteToolsDeps{Store: rowreads.WithRepo(f.h.Repo()), Rows: workspaceRowsOf(f.h.Repo()), ToolCalls: toolCallsOf(f.h.Repo()), ToolExecutor: executor, Preemption: store.NewAgentMessageExtStore(f.h.Repo().ORM())})
	plain, assigns := "call-plain-"+uuid.NewString(), "call-assigns-"+uuid.NewString()
	input := ExecuteToolsInput{
		ChatID: f.chat.ID, Thread: f.chat.ID, Capabilities: caps.Proto(),
		ToolCalls: []message.ToolCall{
			{ID: plain, Name: name, Input: `{"issue_id":"1"}`},
			{ID: assigns, Name: name, Input: `{"issue_id":"1","assigned_to":"someone"}`},
		},
	}.V3()
	input.Runtime.EndUserRun = true

	var output ExecuteToolsOutput
	require.NoError(t, f.h.ExecuteActivity(activity.Execute, input, &output))

	results := output.GetToolResults()
	require.Len(t, results, 2)
	assert.False(t, results[0].GetIsError(), "%s", results[0].GetContent())
	assert.True(t, results[1].GetIsError())
	assert.Contains(t, results[1].GetContent(), "'assigned_to' is the workflow's to set")
	assert.Equal(t, 1, executor.GetExecutionCount(plain))
	assert.Zero(t, executor.GetExecutionCount(assigns))
}
