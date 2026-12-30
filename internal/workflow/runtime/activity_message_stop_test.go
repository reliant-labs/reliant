// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	rtemporal "github.com/reliant-labs/reliant/internal/temporal"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// errorEventRepo records the errors shown in the chat.
type errorEventRepo struct {
	wrapperTestRepo
	mu     sync.Mutex
	errors []string
}

func (r *errorEventRepo) CreateChatUpdate(_ context.Context, _ string, kind reliantv1.ChatUpdateType, _, data string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if kind == db.UpdateTypeError {
		r.errors = append(r.errors, data)
	}
	return nil
}

// What a stop does to a node's message, for a step whose next dispatch would
// save its message again (execute_tools) and for a call_llm's reply.
func TestWrapperSave_Stops(t *testing.T) {
	t.Parallel()
	const (
		pause      = "pause"
		workerStop = "worker stop"
		deadline   = "deadline"
	)
	for _, tc := range []struct {
		name    string
		tools   bool // an execute_tools step; a call_llm otherwise
		stop    string
		during  bool // the stop comes while the message is being written
		stuck   bool // that write ends only with its context, soon after the stop
		slow    bool // that write goes through later, unless its context ends first
		fails   bool // the activity itself fails once it was stopped
		saved   bool
		errType string // the step's failure, "" when it completes
		shown   bool   // an error in the chat
	}{
		{name: "tools, pause before the save", tools: true, stop: pause},
		{name: "tools, pause during the save", tools: true, stop: pause, during: true, slow: true, errType: "canceled"},
		{name: "tools, worker stop before the save", tools: true, stop: workerStop, saved: true},
		{name: "tools, worker stop during the save", tools: true, stop: workerStop, during: true, saved: true},
		{name: "tools, worker stop and a stuck save", tools: true, stop: workerStop, during: true, stuck: true, errType: "WorkerShutdown"},
		{name: "reply, pause during a slow save", stop: pause, during: true, slow: true, saved: true},
		{name: "reply, pause and a stuck save", stop: pause, during: true, stuck: true, errType: "canceled"},
		{name: "reply, worker stop and a stuck save", stop: workerStop, during: true, stuck: true, errType: "WorkerShutdown"},
		{name: "reply, pause makes the call fail", stop: pause, fails: true, errType: "canceled"},
		{name: "reply, deadline before the save", stop: deadline, errType: "deadline", shown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			background, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.stop == deadline {
				var expire context.CancelFunc
				background, expire = context.WithTimeout(background, time.Second)
				defer expire()
			}
			stopping := make(chan struct{})
			var actCtx context.Context
			stop := func() {
				switch tc.stop {
				case pause:
					cancel()
				case workerStop:
					close(stopping)
				}
				<-actCtx.Done()
			}

			repo, writer := &errorEventRepo{}, &recordingMessageWriter{}
			registry := NewActivityRegistry(ActivityRegistryDeps{Store: repo, Workflows: repo})
			registry.messageSaveAfterStop = 5 * time.Second
			if tc.stuck {
				registry.messageSaveAfterStop = 20 * time.Millisecond
			}
			registry.SetMessageWriter(messageWriterFunc(func(ctx context.Context, rtx types.RuntimeContext, args *reliantv1.SaveMessageNodeArgs, identity types.MessageIdentity) (*reliantv1.SaveMessageOutput, error) {
				if tc.during {
					stop()
				}
				if tc.stuck {
					<-ctx.Done()
				}
				if tc.slow {
					select {
					case <-ctx.Done():
					case <-time.After(300 * time.Millisecond):
					}
				}
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return writer.WriteMessage(ctx, rtx, args, identity)
			}))

			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestActivityEnvironment()
			env.SetDataConverter(rtemporal.NewFlexibleDataConverter())
			env.SetTestTimeout(30 * time.Second)
			env.SetWorkerOptions(worker.Options{BackgroundActivityContext: background})
			env.SetWorkerStopChannel(stopping)

			begin := func(ctx context.Context) error {
				actCtx = ctx
				if !tc.during {
					stop()
				}
				if tc.fails {
					return errors.New("the provider hung up")
				}
				return nil
			}
			name, input := "CallLLM", callLLMInput(saveRequest(agentAssistantSave(), nil))
			if tc.tools {
				name = "ExecuteTools"
				input.Node = &reliantv1.Node{Id: "execute_tools", Type: model.NodeTypeExecuteTools}
				input.Runtime.StepID, input.Runtime.AssistantMessageID = "execute_tools", ""
				input.Runtime.SaveMessage = saveRequest(&reliantv1.SaveMessageConfig{Role: celLit("tool"), ToolResults: celExpr("{{output.tool_results}}")}, nil)
				registerWrapped(env, registry, name, func(ctx context.Context, _ types.ActivityInput) (*reliantv1.ExecuteToolsOutput, error) {
					err := begin(ctx)
					return &reliantv1.ExecuteToolsOutput{ToolResults: []*reliantv1.ToolResultMsg{{ToolCallId: "tc1", Name: "view", Content: "a file"}}}, err
				})
			} else {
				registerWrapped(env, registry, name, func(ctx context.Context, _ types.ActivityInput) (*reliantv1.CallLLMOutput, error) {
					return thinkingCallLLMOutput(), begin(ctx)
				})
			}

			_, err := env.ExecuteActivity(name, input)
			switch tc.errType {
			case "":
				require.NoError(t, err)
			case "WorkerShutdown":
				var app *temporal.ApplicationError
				require.ErrorAs(t, err, &app)
				assert.Equal(t, "WorkerShutdown", app.Type())
				assert.False(t, app.NonRetryable(), "the next worker takes the step again")
			default:
				require.Error(t, err)
			}
			want := 0
			if tc.saved {
				want = 1
			}
			assert.Len(t, writer.messages(), want)
			assert.Equal(t, tc.shown, len(repo.errors) > 0, "errors in the chat: %v", repo.errors)
			for _, row := range repo.stepRows() {
				if row.Success != nil && *row.Success {
					assert.Empty(t, tc.errType, "a step whose message is missing must not be recorded as completed")
				}
			}
		})
	}
}

// The save's context ends at the step's deadline on a timer of its own. While
// that timer is late, the deadline itself still keeps the message out.
func TestWrapperSave_DeadlinePassedBeforeItsTimer(t *testing.T) {
	t.Parallel()
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	input, writer := callLLMInput(saveRequest(agentAssistantSave(), nil)), &recordingMessageWriter{}
	wrapper := NewActivityWrapper("CallLLM", func(context.Context, types.ActivityInput) (*reliantv1.CallLLMOutput, error) {
		return thinkingCallLLMOutput(), nil
	}, &errorEventRepo{})
	wrapper.messageWriter = func() MessageWriter { return writer }

	save := func(ctx context.Context) error {
		return wrapper.saveActivityMessage(ctx, context.Background(), nil, input, extractActivityInputInfo(input),
			activity.Info{ActivityType: activity.Type{Name: "CallLLM"}, ActivityID: "call_llm-1", Attempt: 1}, thinkingCallLLMOutput())
	}
	require.ErrorIs(t, save(expired), context.DeadlineExceeded)
	assert.Empty(t, writer.messages())
	require.NoError(t, save(context.Background()))
	assert.Len(t, writer.messages(), 1, "the same save before the deadline")
}
