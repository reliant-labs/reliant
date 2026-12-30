// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflow/stopreason"
)

// A turn the provider declined part-way keeps what it had produced, so the
// chat has to be told that it was declined. A turn that goes on with its tool
// results, or that ended on its own, has nothing to tell.
func TestCallLLM_ARefusedTurnIsReported(t *testing.T) {
	t.Parallel()
	call := []message.ToolCall{{ID: "call-1", Name: "view", Input: `{"file_path":"a.go"}`, Finished: true}}
	for name, tc := range map[string]struct {
		driver     signedThinkingDriver
		stopReason string
		notices    []string
	}{
		"refused with signed reasoning": {
			signedThinkingDriver{thinking: "weighing it", signature: "sig", finish: message.FinishReasonRefusal},
			stopreason.Refused, []string{"provider_refused_turn"},
		},
		"refused with sealed reasoning": {
			signedThinkingDriver{redacted: "Sealed==", finish: message.FinishReasonRefusal},
			stopreason.Refused, []string{"provider_refused_turn"},
		},
		"refused with nothing": {
			signedThinkingDriver{finish: message.FinishReasonRefusal},
			stopreason.Refused, []string{"provider_empty_response"},
		},
		"refused after calling a tool": {
			signedThinkingDriver{thinking: "weighing it", signature: "sig", toolCalls: call, finish: message.FinishReasonRefusal},
			stopreason.ToolUse, nil,
		},
		"ended on its own": {
			signedThinkingDriver{thinking: "weighing it", signature: "sig"},
			stopreason.Done, nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := NewIdempotencyTestHelper(t)
			defer h.Cleanup()
			ctx := context.Background()
			project := h.CreateTestProject(ctx, "proj-refused", "user-refused")
			chat := h.CreateTestChat(ctx, "chat-refused", project.ID, project.UserID)
			h.CreateTestUserMessage(ctx, chat.ID, chat.ID)

			driver := tc.driver
			activity := NewCallLLMActivity(CallLLMDeps{Store: catalogpintest.Repo(t, h.Repo()), Mailbox: store.NewAgentMessageExtStore(h.Repo().ORM()), Threads: newThreadsFor(h), Spawns: store.NewToolCallExtStore(h.Repo().ORM()), Hub: nil, ToolsFactory: nil, ConfigProvider: &staticConfigProvider{}, DriverResolver: func(context.Context, string, models.Preferences, ...llm.DriverOption) (llm.Driver, error) {
				return &driver, nil
			}, MCPBinder: nil})
			var output reliantv1.CallLLMOutput
			require.NoError(t, h.ExecuteActivity(activity.Execute, buildPlainCallLLMInput(chat.ID), &output))
			assert.Equal(t, tc.stopReason, output.GetStopReason())
			assert.Equal(t, tc.notices, errorNotices(t, h, chat.ID))
		})
	}
}

// refusedThenOpenDriver declines the turn and keeps its stream open, so that a
// stop can still cut the turn short.
type refusedThenOpenDriver struct {
	signedThinkingDriver
	declined chan struct{} // closed once the refusal has been read
}

func (d *refusedThenOpenDriver) StreamResponse(ctx context.Context, _ []string, _ []message.Message, _ []tools.Tool) <-chan llm.DriverEvent {
	ch := make(chan llm.DriverEvent)
	go func() {
		defer close(ch)
		refusal := llm.DriverEvent{Type: llm.EventComplete, Response: &llm.DriverResponse{
			Thinking: "weighing it", ThinkingSignature: "sig", FinishReason: message.FinishReasonRefusal,
		}}
		// The second event is only read once the refusal has been handled.
		for _, event := range []llm.DriverEvent{refusal, {Type: llm.EventContentStart}} {
			select {
			case ch <- event:
			case <-ctx.Done():
				return
			}
		}
		close(d.declined)
		<-ctx.Done()
	}()
	return ch
}

// A turn a person stopped is theirs, even when the provider had declined it:
// no notice.
func TestCallLLM_AnInterruptedRefusedTurnIsNotReported(t *testing.T) {
	t.Parallel()
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx := context.Background()
	project := h.CreateTestProject(ctx, "proj-refused", "user-refused")
	chat := h.CreateTestChat(ctx, "chat-refused", project.ID, project.UserID)
	h.CreateTestUserMessage(ctx, chat.ID, chat.ID)

	driver := &refusedThenOpenDriver{declined: make(chan struct{})}
	callLLM := NewCallLLMActivity(CallLLMDeps{Store: catalogpintest.Repo(t, h.Repo()), Mailbox: store.NewAgentMessageExtStore(h.Repo().ORM()), Threads: newThreadsFor(h), Spawns: store.NewToolCallExtStore(h.Repo().ORM()), Hub: nil, ToolsFactory: nil, ConfigProvider: &staticConfigProvider{}, DriverResolver: func(context.Context, string, models.Preferences, ...llm.DriverOption) (llm.Driver, error) {
		return driver, nil
	}, MCPBinder: nil})
	stopped := func(actCtx context.Context, input ActivityInput) (*CallLLMOutput, error) {
		actCtx, stop := context.WithCancel(actCtx)
		defer stop()
		go func() {
			<-driver.declined
			stop()
		}()
		return callLLM.Execute(actCtx, input)
	}
	h.env.RegisterActivity(stopped)
	val, err := h.env.ExecuteActivity(stopped, buildPlainCallLLMInput(chat.ID))
	require.NoError(t, err)
	var output CallLLMOutput
	require.NoError(t, val.Get(&output))
	assert.Equal(t, stopreason.Interrupted, output.StopReason)
	assert.Empty(t, errorNotices(t, h, chat.ID))
}

// errorNotices is the type of every error the chat was told of.
func errorNotices(t *testing.T, h *IdempotencyTestHelper, chatID string) []string {
	t.Helper()
	updates, _, err := store.SnapshotUpdateHeads(context.Background(), h.Repo().ORM(), chatID)
	require.NoError(t, err)
	var notices []string
	for _, u := range updates {
		var p map[string]interface{}
		require.NoError(t, json.Unmarshal([]byte(u.Data), &p))
		if p["update_type"] == "error" {
			kind, _ := p["activity_type"].(string)
			notices = append(notices, kind)
		}
	}
	return notices
}
