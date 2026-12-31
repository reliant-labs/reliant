// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// unreadableLaunch fails every read of a launch event.
type unreadableLaunch struct{ markedLaunch }

func (unreadableLaunch) GetTriggerEventByChat(context.Context, core.TriggerEventKind, string) (*core.TriggerEvent, error) {
	return nil, errors.New("database unavailable")
}

// A run started from an end user's run changes no automation or workflow,
// whether an agent asks or a step; the owner's own runs do.
func TestEndUserStartedRunMayNotChangeWhatRunsLater(t *testing.T) {
	t.Parallel()
	withheld := []string{
		tools.ToolCreateTriggerActivation, tools.ToolUpdateTriggerActivation, tools.ToolEnableTrigger,
		tools.ToolPauseTrigger, tools.ToolDeleteTrigger,
		tools.ToolCreateWorkflow, tools.ToolEditWorkflow, tools.ToolWriteWorkflow,
	}
	ctx := context.Background()
	marked := &ExecuteToolsActivity{triggers: markedLaunch{}}
	unreadable := &ExecuteToolsActivity{triggers: unreadableLaunch{}}
	for _, name := range withheld {
		assert.Contains(t, marked.endUserStartedRefusal(ctx, "chat", name), "end users", name)
		assert.Contains(t, unreadable.endUserStartedRefusal(ctx, "chat", name), "could not be read", name)
		assert.Contains(t, (&ExecuteToolsActivity{}).endUserStartedRefusal(ctx, "chat", name), "could not be read", name)
		assert.Empty(t, (&ExecuteToolsActivity{triggers: &attendanceStore{}}).endUserStartedRefusal(ctx, "chat", name), name)
	}
	for _, name := range []string{tools.ToolFetch, tools.ToolListTriggers, tools.ToolGetWorkflow} {
		assert.Empty(t, unreadable.endUserStartedRefusal(ctx, "chat", name), name)
	}
}

// markLaunchedFromEndUserRun records that the fixture's chat was started from
// an end user's run.
func markLaunchedFromEndUserRun(t *testing.T, f *noMachineFixture) {
	t.Helper()
	payload := map[string]any{}
	runevents.MarkEndUserRun(payload, true)
	created, err := rowreads.Of(f.h.Repo()).CreateTriggerEvent(context.Background(), &core.TriggerEvent{
		ID: uuid.NewString(), UserID: f.chat.UserID, Kind: core.TriggerEventKindAgentStartRun,
		DedupeKey: uuid.NewString(), OccurredAt: time.Now().UTC(), Payload: payload,
		Outcome: core.TriggerEventLaunched, ChatID: &f.chat.ID,
	})
	require.NoError(t, err)
	require.True(t, created)
}

// The refusal is made before the tool is reached, for an agent's call and for
// a workflow step, and an ordinary run reaches the tool.
func TestEndUserStartedRunDoesNotReachTheRefusedTool(t *testing.T) {
	t.Parallel()
	for name, marked := range map[string]bool{"started from an end user's run": true, "ordinary run": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setupNoMachineFixture(t, false)
			if marked {
				markLaunchedFromEndUserRun(t, f)
			}
			executor := newMockToolExecutor()
			assertReached := func(toolCallID, content string, isError bool) {
				t.Helper()
				row, err := rowreads.Of(f.h.Repo()).GetToolCall(context.Background(), toolCallID)
				require.NoError(t, err)
				if !marked {
					assert.False(t, isError, content)
					assert.Equal(t, 1, executor.GetExecutionCount(toolCallID))
					return
				}
				assert.True(t, isError, content)
				assert.Contains(t, content, "end users")
				assert.Zero(t, executor.GetExecutionCount(toolCallID))
				assert.Equal(t, core.ToolCallStatusFailed, row.Status)
				require.NotNil(t, row.ErrorMessage)
				assert.Contains(t, *row.ErrorMessage, "end users")
			}

			agent := f.execute(t, executor, nil, message.ToolCall{
				ID: "call-create", Name: tools.ToolCreateTriggerActivation, Input: `{}`})
			require.Len(t, agent.GetToolResults(), 1)
			assertReached("call-create", agent.GetToolResults()[0].GetContent(), agent.GetToolResults()[0].GetIsError())

			step := NewInvokeToolActivityWithDeps(ExecuteToolsDeps{
				Store: catalogpintest.Repo(t, f.h.Repo()), Triggers: NewTriggerReads(f.h.Repo().ORM()),
				Rows: workspaceRowsOf(f.h.Repo()), ToolCalls: toolCallsOf(f.h.Repo()),
				ToolExecutor: executor, Preemption: store.NewAgentMessageExtStore(f.h.Repo().ORM()),
			})
			var out reliantv1.InvokeToolOutput
			require.NoError(t, f.h.ExecuteActivity(step.Execute, ActivityInput{
				Runtime: RuntimeContext{ChatID: f.chat.ID, Thread: f.chat.ID, WorkflowID: "run", StepID: "pause"},
				Node: &reliantv1.Node{Id: "pause", Type: "invoke_tool", Args: &reliantv1.Node_InvokeTool{InvokeTool: &reliantv1.InvokeToolArgs{
					Tool: &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: tools.ToolPauseTrigger}},
				}}},
			}, &out))
			assertReached(invokeToolCallID("run", "pause", "", 0), out.Content, out.IsError)
		})
	}
}

// No approval card is raised for a call that would be refused.
func TestEndUserStartedRunGetsNoApprovalCard(t *testing.T) {
	t.Parallel()
	a := NewAutomationApprovalActivity(tools.NewToolsFactory(nil)).WithExecutionStore(nil, markedLaunch{}, nil)
	out, err := a.Execute(context.Background(), types.AutomationApprovalInput{
		ChatID: "chat", Thread: "thread", ToolCallID: "call",
		ToolName: tools.ToolCreateTriggerActivation, ToolInput: `{"name":"n"}`,
	})
	require.NoError(t, err)
	assert.Contains(t, out.Refusal, "end users")
	assert.Empty(t, out.Hash)
	assert.Empty(t, out.Title)
}
