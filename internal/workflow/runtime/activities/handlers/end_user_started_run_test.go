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
	"github.com/reliant-labs/reliant/internal/agentruns"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// unreadableLaunch fails every read of a launch event.
type unreadableLaunch struct{ markedLaunch }

func (unreadableLaunch) GetTriggerEventByChat(context.Context, core.TriggerEventKind, string) (*core.TriggerEvent, error) {
	return nil, errors.New("database unavailable")
}

// A run started from an end user's run is refused these tools; the owner's own
// runs are not.
func TestEndUserStartedRunIsRefusedTools(t *testing.T) {
	t.Parallel()
	withheld := []string{
		tools.ToolCreateTriggerActivation, tools.ToolUpdateTriggerActivation, tools.ToolEnableTrigger,
		tools.ToolPauseTrigger, tools.ToolDeleteTrigger, tools.ToolFireTrigger,
		tools.ToolCreateWorkflow, tools.ToolEditWorkflow, tools.ToolWriteWorkflow,
		tools.ToolWriteScenario, tools.ToolEditScenario, tools.ToolDeleteScenario, tools.RunScenarioToolName,
		tools.ToolManageMachine, tools.ToolManageMachinePool, tools.ToolManageChange,
		tools.ToolStopChangeArm,
	}
	ctx := context.Background()
	marked := &ExecuteToolsActivity{triggers: markedLaunch{}}
	unreadable := &ExecuteToolsActivity{triggers: unreadableLaunch{}}
	ordinary := &ExecuteToolsActivity{triggers: &attendanceStore{}, limits: &launchLimits{chats: &launchChats{}}}
	for _, name := range withheld {
		assert.Contains(t, marked.endUserStartedRefusal(ctx, "chat", name), "end users", name)
		assert.Contains(t, unreadable.endUserStartedRefusal(ctx, "chat", name), "could not be read", name)
		assert.Contains(t, (&ExecuteToolsActivity{}).endUserStartedRefusal(ctx, "chat", name), "could not be read", name)
		assert.Empty(t, ordinary.endUserStartedRefusal(ctx, "chat", name), name)
	}
	for _, name := range []string{tools.ToolFetch, tools.ToolWebSearch, tools.StartRunToolName} {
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

			agent := f.execute(t, executor, orchestratorOffering(tools.ToolCreateTriggerActivation), message.ToolCall{
				ID: "call-create", Name: tools.ToolCreateTriggerActivation, Input: `{}`})
			require.Len(t, agent.GetToolResults(), 1)
			assertReached("call-create", agent.GetToolResults()[0].GetContent(), agent.GetToolResults()[0].GetIsError())

			step := NewInvokeToolActivityWithDeps(ExecuteToolsDeps{
				Store: catalogpintest.Repo(t, f.h.Repo()), Triggers: NewTriggerReads(f.h.Repo().ORM()),
				Rows: workspaceRowsOf(f.h.Repo()), ToolCalls: toolCallsOf(f.h.Repo()),
				ToolExecutor: executor, Preemption: store.NewAgentMessageExtStore(f.h.Repo().ORM()),
			})
			var out reliantv1.InvokeToolOutput
			err := f.h.ExecuteActivity(step.Execute, ActivityInput{
				Runtime: RuntimeContext{ChatID: f.chat.ID, Thread: f.chat.ID, WorkflowID: "run", StepID: "pause"},
				Node: &reliantv1.Node{Id: "pause", Type: "invoke_tool", Args: &reliantv1.Node_InvokeTool{InvokeTool: &reliantv1.InvokeToolArgs{
					Tool: &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: tools.ToolPauseTrigger}},
				}}},
			}, &out)
			if marked {
				// The step fails, as an end user's run's does.
				require.ErrorContains(t, err, "end users")
				assert.Zero(t, executor.GetExecutionCount(invokeToolCallID("run", "pause", "", 0)))
				return
			}
			require.NoError(t, err)
			assertReached(invokeToolCallID("run", "pause", "", 0), out.Content, out.IsError)
		})
	}
}

// A call whose run's limit cannot be read is not run, and its result says so
// as an error: the model is never told it went through.
func TestAnUnreadableLimitRunsNothingOfTheCall(t *testing.T) {
	t.Parallel()
	assertNotRun := func(t *testing.T, content string, isError bool) {
		t.Helper()
		assert.True(t, isError, content)
		assert.Contains(t, content, "was not run")
		assert.Contains(t, content, "try again")
	}

	t.Run("execute_tools", func(t *testing.T) {
		t.Parallel()
		f := setupNoMachineFixture(t, false)
		executor := newMockToolExecutor()
		activity := NewExecuteToolsActivity(ExecuteToolsDeps{
			Store: rowreads.WithRepo(f.h.Repo()), Triggers: &faultyLaunches{failures: 1000},
			Rows: workspaceRowsOf(f.h.Repo()), ToolCalls: toolCallsOf(f.h.Repo()),
			ToolExecutor: executor, Preemption: store.NewAgentMessageExtStore(f.h.Repo().ORM()),
		})
		// A call a model turn made of a tool no limited run has, and one no
		// turn made: both ask for the limit.
		for id, caps := range map[string]*reliantv1.ToolCapabilities{
			"call-turn": orchestratorOffering(tools.ToolCreateTriggerActivation),
			"call-bare": nil,
		} {
			var out ExecuteToolsOutput
			require.NoError(t, f.h.ExecuteActivity(activity.Execute, ExecuteToolsInput{
				ChatID: f.chat.ID, Thread: f.chat.ID, Capabilities: caps,
				ToolCalls: []message.ToolCall{{ID: id, Name: tools.ToolCreateTriggerActivation, Input: `{}`}},
			}, &out))
			require.Len(t, out.GetToolResults(), 1)
			assertNotRun(t, out.GetToolResults()[0].GetContent(), out.GetToolResults()[0].GetIsError())
			assert.Zero(t, executor.GetExecutionCount(id))
			row, err := rowreads.Of(f.h.Repo()).GetToolCall(context.Background(), id)
			require.NoError(t, err)
			assert.Equal(t, core.ToolCallStatusFailed, row.Status)
		}
	})

	t.Run("invoke_tool", func(t *testing.T) {
		t.Parallel()
		f := setupNoMachineFixture(t, false)
		executor := newMockToolExecutor()
		step := NewInvokeToolActivityWithDeps(ExecuteToolsDeps{
			Store: catalogpintest.Repo(t, f.h.Repo()), Triggers: &faultyLaunches{failures: 1000},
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
		assertNotRun(t, out.Content, out.IsError)
		assert.Zero(t, executor.GetExecutionCount(invokeToolCallID("run", "pause", "", 0)))
	})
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

// orchestratorOffering is a capability set that offers names to an agent that
// may start runs, so the tier check lets these calls through.
func orchestratorOffering(names ...string) *reliantv1.ToolCapabilities {
	return tools.ResolveCapabilities(tools.CapabilityInputs{
		Access:     tools.ResolveToolAccess(names, nil, nil),
		Permission: tools.PermissionOrchestrator,
	}).Proto()
}

type recordingFirer struct{ fired []string }

func (f *recordingFirer) FireTrigger(_ context.Context, _, triggerID string) (string, error) {
	f.fired = append(f.fired, triggerID)
	return "fire-1", nil
}

// fire_trigger, as the server runs it: a marked run starts nothing.
func TestEndUserStartedRunCannotFireATrigger(t *testing.T) {
	t.Parallel()
	for name, marked := range map[string]bool{"started from an end user's run": true, "ordinary run": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setupNoMachineFixture(t, false)
			if marked {
				markLaunchedFromEndUserRun(t, f)
			}
			firer := &recordingFirer{}
			executor := toolexec.NewLocalToolExecutor(tools.NewToolsFactory(&tools.ToolsOptions{
				Repo: f.h.Repo().ORM(), TriggerFirer: firer,
			}))
			out := f.execute(t, executor, orchestratorOffering(tools.ToolFireTrigger), message.ToolCall{
				ID: "call-fire", Name: tools.ToolFireTrigger, Input: `{"trigger_id":"t1"}`})
			require.Len(t, out.GetToolResults(), 1)
			result := out.GetToolResults()[0]
			if !marked {
				assert.False(t, result.GetIsError(), result.GetContent())
				assert.Equal(t, []string{"t1"}, firer.fired)
				return
			}
			assert.True(t, result.GetIsError(), result.GetContent())
			assert.Contains(t, result.GetContent(), "end users")
			assert.Empty(t, firer.fired)
		})
	}
}

// chatLauncher stands in for the launcher: it creates the chat and records the
// launch event it was handed.
type chatLauncher struct {
	t       *testing.T
	f       *noMachineFixture
	started *noMachineFixture
}

func (l *chatLauncher) Launch(ctx context.Context, ev launch.Event, _ launch.Spec) (*launch.Result, error) {
	// Not CreateTestChat: it also makes the thread "0", once per database.
	chat := &db.Chat{ID: "chat-" + uuid.NewString(), ProjectID: l.f.chat.ProjectID, UserID: l.f.chat.UserID}
	require.NoError(l.t, rowreads.Of(l.f.h.Repo()).CreateChat(ctx, chat))
	_, err := rowreads.Of(l.f.h.Repo()).CreateThread(ctx, &db.Thread{ID: chat.ID, ChatID: chat.ID})
	require.NoError(l.t, err)
	created, err := rowreads.Of(l.f.h.Repo()).CreateTriggerEvent(ctx, &core.TriggerEvent{
		ID: uuid.NewString(), UserID: chat.UserID, Kind: ev.Kind, DedupeKey: ev.DedupeKey,
		OccurredAt: ev.OccurredAt, Payload: ev.Payload, Outcome: core.TriggerEventLaunched, ChatID: &chat.ID,
	})
	require.NoError(l.t, err)
	require.True(l.t, created)
	l.started = &noMachineFixture{h: l.f.h, chat: chat}
	return &launch.Result{Chat: chat}, nil
}

// The mark passes through start_run, so the run it starts is refused too.
func TestRunStartedByAnEndUserStartedRunIsRefusedToo(t *testing.T) {
	t.Parallel()
	f := setupNoMachineFixture(t, false)
	markLaunchedFromEndUserRun(t, f)
	launcher := &chatLauncher{t: t, f: f}
	starter := startRunNodeExecutor{tool: tools.NewStartRunTool(tools.WithChats(f.h.Repo()),
		store.NewTriggerEventExtStore(f.h.Repo().ORM()), agentruns.New(launcher, nil))}
	out := f.execute(t, starter, orchestratorOffering(tools.StartRunToolName), message.ToolCall{ID: "call-start", Name: tools.StartRunToolName,
		Input: `{"workflow":"builtin://agent","message":"go"}`})
	require.Len(t, out.GetToolResults(), 1)
	require.False(t, out.GetToolResults()[0].GetIsError(), out.GetToolResults()[0].GetContent())
	require.NotNil(t, launcher.started)

	executor := newMockToolExecutor()
	refused := launcher.started.execute(t, executor, orchestratorOffering(tools.ToolCreateTriggerActivation), message.ToolCall{
		ID: "call-create", Name: tools.ToolCreateTriggerActivation, Input: `{}`})
	require.Len(t, refused.GetToolResults(), 1)
	assert.True(t, refused.GetToolResults()[0].GetIsError())
	assert.Contains(t, refused.GetToolResults()[0].GetContent(), "end users")
	assert.Zero(t, executor.GetExecutionCount("call-create"))
}
