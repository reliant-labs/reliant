// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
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

// The partial of an interrupted turn is shown in the transcript only when the
// node's save_message had declared the reply part of it. It is saved either
// way, and the turn that resumes continues it.
func TestCallLLM_InterruptedPartialFollowsSaveMessage(t *testing.T) {
	t.Parallel()
	expr := func(s string) *reliantv1.CelString {
		return &reliantv1.CelString{Value: &reliantv1.CelString_Expr{Expr: s}}
	}
	save := func(content, style string) *reliantv1.SaveMessageConfig {
		c := &reliantv1.SaveMessageConfig{
			Role:      expr("{{output.message.role}}"),
			Content:   expr(content),
			ToolCalls: expr("{{output.tool_calls}}"),
		}
		if style != "" {
			c.DisplayStyle = expr(style)
		}
		return c
	}
	const text = "{{output.message.text}}"
	for _, tc := range []struct {
		name   string
		save   *reliantv1.SaveMessageConfig
		hidden bool
	}{
		{"declared visible", save(text, ""), false},
		{"declared hidden", save(text, "hidden"), true},
		{"not saved", nil, true},
		{"left open", save("{{has(output.tool_calls) && size(output.tool_calls) > 0 ? '' : output.message.text}}", ""), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			driver := &scriptedDriver{
				scripts:   []turnScript{streamThenHang, answer},
				replies:   []string{"", "spec, then implement the feature."},
				streaming: make(chan struct{}),
			}
			f := newCutOffFixture(t, driver)
			cutID := uuid.NewString()
			input := f.dispatch(cutID)
			if tc.save != nil {
				input.Runtime.SaveMessage = &types.SaveMessageRequest{Config: tc.save}
			}
			f.interruptThroughRealWrapper(t, input)

			require.Equal(t, map[string]string{cutID: cutOffPartial}, f.assistantTexts(t), "the partial is saved either way")
			msgs, err := rowreads.Of(f.h.Repo()).ListMessages(context.Background(), f.chatID, db.MessageListOptions{})
			require.NoError(t, err)
			for _, m := range msgs {
				if m.ID == cutID {
					assert.Equal(t, tc.hidden, messageproto.IsHidden(m))
				}
			}

			redispatch := f.dispatch(uuid.NewString())
			redispatch.Runtime.CutOffMessageID = cutID
			var out CallLLMOutput
			require.NoError(t, f.h.ExecuteActivity(f.activity.Execute, redispatch, &out))
			calls := driver.calls()
			require.Len(t, calls, 2, "the resumed turn called the provider")
			sent := calls[1]
			assert.Equal(t, 1, countText(sent, cutOffPartial), "the model still has the partial, once")
			last := sent[len(sent)-1]
			assert.Equal(t, message.User, last.Role)
			assert.Equal(t, resumeContinueText, last.Content().String())
		})
	}
}

// A completion event can populate tool calls before cancellation. Persist all
// of them for model history, but expose the partial only if both parts were
// declared visible by save_message.
func TestCallLLM_InterruptedPartialWithToolCalls(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		live   types.LiveTranscript
		calls  bool
		hidden bool
	}{
		{"text visible calls omitted or filtered", types.LiveTranscript{Text: true}, true, true},
		{"text visible no calls", types.LiveTranscript{Text: true}, false, false},
		{"both declared", types.LiveTranscript{Text: true, ToolCalls: true}, true, false},
		{"text hidden", types.LiveTranscript{ToolCalls: true}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newCutOffFixture(t, &scriptedDriver{})
			id := uuid.NewString()
			rtx := f.dispatch(id).Runtime
			rtx.LiveTranscript = tc.live
			output := &reliantv1.CallLLMOutput{MessageId: id, ResponseText: cutOffPartial}
			if tc.calls {
				output.ToolCalls = messageToolCallsToProto([]message.ToolCall{{ID: "call-1", Name: "shell", Input: `{}`}})
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			f.activity.persistInterruptedTurn(ctx, rtx, f.chatID, output)
			require.Equal(t, map[string]string{id: cutOffPartial}, f.assistantTexts(t), "text survives for model history")

			msgs, err := rowreads.Of(f.h.Repo()).ListMessages(context.Background(), f.chatID, db.MessageListOptions{})
			require.NoError(t, err)
			found := false
			for _, m := range msgs {
				if m.ID != id {
					continue
				}
				found = true
				assert.Equal(t, tc.hidden, messageproto.IsHidden(m))
				blocks, err := rowreads.Of(f.h.Repo()).ListContentBlocks(context.Background(), id)
				require.NoError(t, err)
				calls := 0
				for _, b := range blocks {
					if b.BlockType == reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_CALL {
						calls++
						require.NotNil(t, b.ToolCallID)
						assert.Equal(t, "call-1", *b.ToolCallID)
					}
				}
				if tc.calls {
					assert.Equal(t, 1, calls, "excluded calls survive in model history")
				} else {
					assert.Zero(t, calls)
				}
			}
			require.True(t, found, "the interrupted partial was persisted")
		})
	}
}

// interruptThroughRealWrapper runs input through the ActivityWrapper, which
// decides what of the reply is declared, and cancels it once the driver has
// streamed its partial.
func (f *cutOffFixture) interruptThroughRealWrapper(t *testing.T, input ActivityInput) {
	t.Helper()
	registry := runtime.NewActivityRegistry(runtime.ActivityRegistryDeps{Store: wrapperStore{}, Workflows: wrapperStore{}})
	runtime.RegisterActivity[ActivityInput, *CallLLMOutput](registry, f.activity)
	fn, err := registry.Get(f.activity.Name())
	require.NoError(t, err)

	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.SetDataConverter(rtemporal.NewFlexibleDataConverter())
	env.SetTestTimeout(30 * time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	env.SetWorkerOptions(worker.Options{BackgroundActivityContext: ctx})
	env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: f.activity.Name()})
	go func() {
		<-f.driver.streaming
		cancel()
	}()
	_, _ = env.ExecuteActivity(f.activity.Name(), input) // a cancelled activity's result is discarded
}
