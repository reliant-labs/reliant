// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/worker"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/messageproto"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rowreads"
	rtemporal "github.com/reliant-labs/reliant/internal/temporal"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// stoppedTurn is call_llm on a run, or a worker, that is stopped once the call
// has its whole reply: as it ends, before the wrapper saves, or while it does.
type stoppedTurn struct {
	*CallLLMActivity
	runtime.MessageWriter
	MailboxQueue
	at    stopMoment
	calls func() [][]message.Message
	stop  func()
	ctx   context.Context // the call's own, which the stop cancels
}

type stopMoment int

const (
	beforeSave stopMoment = iota
	duringSave
	asTheCallEnds
)

func (s *stoppedTurn) Execute(ctx context.Context, input ActivityInput) (*CallLLMOutput, error) {
	s.ctx = ctx
	out, err := s.CallLLMActivity.Execute(ctx, input)
	if s.at == beforeSave {
		s.stopNow()
	}
	return out, err
}

// ListQueuedAgentMessagesForThread is the last thing a call does with a
// finished reply in hand.
func (s *stoppedTurn) ListQueuedAgentMessagesForThread(ctx context.Context, thread string) ([]*db.AgentMessage, error) {
	if s.at == asTheCallEnds && len(s.calls()) == 1 {
		s.stopNow()
	}
	return s.MailboxQueue.ListQueuedAgentMessagesForThread(ctx, thread)
}

func (s *stoppedTurn) WriteMessage(ctx context.Context, rtx types.RuntimeContext, args *reliantv1.SaveMessageNodeArgs, identity types.MessageIdentity) (*reliantv1.SaveMessageOutput, error) {
	if s.at == duringSave {
		s.stopNow()
	}
	return s.MessageWriter.WriteMessage(ctx, rtx, args, identity)
}

func (s *stoppedTurn) stopNow() {
	s.stop()
	<-s.ctx.Done()
}

// errorEventStore records the errors shown in the chat.
type errorEventStore struct {
	wrapperStore
	mu     sync.Mutex
	errors []string
}

func (s *errorEventStore) CreateChatUpdate(_ context.Context, _ string, kind reliantv1.ChatUpdateType, _, data string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if kind == db.UpdateTypeError {
		s.errors = append(s.errors, data)
	}
	return nil
}

// A stop can land after the reply is finished and before it is saved. The
// reply is then saved all the same, once, as the node's save_message says.
func TestCallLLM_StopAfterTheReplySavesItOnce(t *testing.T) {
	t.Parallel()
	const reply = "The whole reply."
	expr := func(s string) *reliantv1.CelString {
		return &reliantv1.CelString{Value: &reliantv1.CelString_Expr{Expr: s}}
	}
	for _, tc := range []struct {
		name       string
		at         stopMoment
		workerStop bool
		toolCall   bool
		unsaved    bool // the node has no save_message
	}{
		{name: "pause before the save"},
		{name: "pause before the save, with a tool call", toolCall: true},
		{name: "pause during the save", at: duringSave},
		{name: "pause during the save, with a tool call", at: duringSave, toolCall: true},
		{name: "worker stop before the save", workerStop: true},
		{name: "worker stop during the save", workerStop: true, at: duringSave},
		{name: "pause as the call ends", at: asTheCallEnds},
		{name: "worker stop as the call ends", at: asTheCallEnds, workerStop: true},
		{name: "pause as the call ends, reply not saved by the node", at: asTheCallEnds, unsaved: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			driver := &scriptedDriver{scripts: []turnScript{answer, answer}, replies: []string{reply, "And the rest."}}
			if tc.toolCall {
				driver.toolCalls = []message.ToolCall{{ID: "call-1", Name: "shell", Input: `{}`, Type: "function", Finished: true}}
			}
			f := newCutOffFixture(t, driver)

			background, pause := context.WithCancel(context.Background())
			defer pause()
			workerStop := make(chan struct{})
			turn := &stoppedTurn{CallLLMActivity: f.activity, MailboxQueue: f.activity.mailbox, at: tc.at, calls: driver.calls, stop: pause,
				MessageWriter: NewSaveMessageActivity(SaveMessageDeps{Store: rowreads.WithRepo(f.h.Repo()), Threads: newThreadsFor(f.h)})}
			if tc.workerStop {
				turn.stop = sync.OnceFunc(func() { close(workerStop) })
			}
			f.activity.mailbox = turn
			rows := &errorEventStore{}
			registry := runtime.NewActivityRegistry(runtime.ActivityRegistryDeps{Store: rows, Workflows: rows})
			registry.SetMessageWriter(turn)
			runtime.RegisterActivity[ActivityInput, *CallLLMOutput](registry, turn)
			fn, err := registry.Get(f.activity.Name())
			require.NoError(t, err)

			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestActivityEnvironment()
			env.SetDataConverter(rtemporal.NewFlexibleDataConverter())
			env.SetTestTimeout(30 * time.Second)
			env.SetWorkerOptions(worker.Options{BackgroundActivityContext: background})
			env.SetWorkerStopChannel(workerStop)
			env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: f.activity.Name()})

			id := uuid.NewString()
			input := f.dispatch(id)
			if !tc.unsaved {
				input.Runtime.SaveMessage = &types.SaveMessageRequest{Config: &reliantv1.SaveMessageConfig{
					Role: expr("{{output.message.role}}"), Content: expr("{{output.message.text}}"), ToolCalls: expr("{{output.tool_calls}}")}}
			}
			_, err = env.ExecuteActivity(f.activity.Name(), input)
			assert.NoError(t, err)

			if tc.unsaved {
				assert.Empty(t, f.assistantTexts(t), "a stop saves nothing the node leaves out")
				return
			}
			assert.Equal(t, map[string]string{id: reply}, f.assistantTexts(t), "the reply is saved once, under the id it streamed under")
			assert.Empty(t, rows.errors, "a stop is not an error of the turn")
			msgs, err := rowreads.Of(f.h.Repo()).ListMessages(context.Background(), f.chatID, db.MessageListOptions{})
			require.NoError(t, err)
			for _, m := range msgs {
				assert.False(t, messageproto.IsHidden(m))
			}

			// The resumed run dispatches the step again. The model reads the
			// reply once, and a tool call it made has a result.
			redispatch := f.dispatch(uuid.NewString())
			redispatch.Runtime.CutOffMessageID = id
			var out CallLLMOutput
			require.NoError(t, f.h.ExecuteActivity(f.activity.Execute, redispatch, &out))
			require.Len(t, driver.calls(), 2)
			sent := driver.calls()[1]
			assert.Equal(t, 1, countText(sent, reply))
			last := sent[len(sent)-1]
			if tc.toolCall {
				// As text: this request offers no tools.
				assert.Contains(t, last.Content().String(), InterruptedToolResultContent)
			} else {
				assert.Equal(t, resumeContinueText, last.Content().String())
			}
		})
	}
}
