// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow/stopreason"
)

func (f *fetchResultFixture) input(t *testing.T) {
	t.Helper()
	_, err := newThreadsFor(f.h).SaveMessage(context.Background(), threads.SaveMessageOpts{
		ChatID: f.chatID, Thread: f.threadID, Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), Content: "the next order",
	})
	require.NoError(t, err)
}

func (f *fetchResultFixture) toolResult(t *testing.T) {
	t.Helper()
	_, err := newThreadsFor(f.h).SaveMessage(context.Background(), threads.SaveMessageOpts{
		ChatID: f.chatID, Thread: f.threadID, Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_TOOL),
		ToolResults: []threads.ToolResult{{ToolCallID: "call-1", Name: "view", Content: "a file"}},
	})
	require.NoError(t, err)
}

func (f *fetchResultFixture) reasoning(t *testing.T) {
	t.Helper()
	_, err := newThreadsFor(f.h).SaveMessage(context.Background(), threads.SaveMessageOpts{
		ChatID: f.chatID, Thread: f.threadID, Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT),
		Thinking: &threads.ThinkingContent{Signature: "sealed"},
	})
	require.NoError(t, err)
}

const oldAnswer = "an answer from before"

// An agent whose turn produced nothing has not answered, whatever stopped it:
// its earlier message is never handed to its parent as the answer.
func TestFetchThreadResult_AnEarlierMessageIsNoAnswer(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"", stopreason.Done, stopreason.Refused, stopreason.Truncated, stopreason.Error, stopreason.Interrupted} {
		t.Run("reason "+reason, func(t *testing.T) {
			t.Parallel()
			f := setupFetchResultFixture(t)
			defer f.h.Cleanup()
			f.saveAssistant(t, ptr.Of(oldAnswer), "")
			assert.Equal(t, FetchThreadResultOutput{Content: oldAnswer}, f.fetchEnded(t, stopreason.Done))

			f.input(t)
			out := f.fetchEnded(t, reason)
			assert.True(t, out.IsError)
			assert.NotContains(t, out.Content, oldAnswer)
			assert.NotContains(t, out.Content, "tool call")
		})
	}
}

// A refused agent's parent is told so and what is left to do, whatever the
// agent's thread holds; what the refused turn had written is marked as that.
func TestFetchThreadResult_Refused(t *testing.T) {
	t.Parallel()
	for name, turn := range map[string]func(*testing.T, *fetchResultFixture){
		"nothing":   func(*testing.T, *fetchResultFixture) {},
		"reasoning": func(t *testing.T, f *fetchResultFixture) { f.reasoning(t) },
		"some text": func(t *testing.T, f *fetchResultFixture) { f.saveAssistant(t, ptr.Of("I started on"), "") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setupFetchResultFixture(t)
			defer f.h.Cleanup()
			f.saveAssistant(t, ptr.Of(oldAnswer), "")
			f.input(t)
			turn(t, f)
			out := f.fetchEnded(t, stopreason.Refused)
			assert.True(t, out.IsError)
			assert.Contains(t, out.Content, "safety system declined this agent's last turn")
			assert.Contains(t, out.Content, "start a fresh agent with a narrower task; otherwise give it to a person")
			assert.NotContains(t, out.Content, oldAnswer)
			assert.Equal(t, name == "some text", assert.ObjectsAreEqual(true, len(out.Content) > 12 && out.Content[len(out.Content)-12:] == "I started on"))
		})
	}
}

// Only an agent that called a tool is said to have.
func TestFetchThreadResult_ReasoningAloneIsNoToolCall(t *testing.T) {
	t.Parallel()
	f := setupFetchResultFixture(t)
	defer f.h.Cleanup()
	f.reasoning(t)
	out := f.fetchEnded(t, stopreason.Error)
	assert.True(t, out.IsError)
	assert.Contains(t, out.Content, "Its last turn ended after reasoning, with no answer and no tool call")
	assert.NotContains(t, out.Content, "still working")
}

// An agent stopped at its turn limit wrote its last message in its last turn:
// the tool results after it do not make that an earlier one.
func TestFetchThreadResult_TurnLimit(t *testing.T) {
	t.Parallel()
	f := setupFetchResultFixture(t)
	defer f.h.Cleanup()
	f.saveAssistant(t, ptr.Of("half done, checking the rest"), "view")
	f.toolResult(t)
	assert.Equal(t, FetchThreadResultOutput{Content: "half done, checking the rest"}, f.fetchEnded(t, stopreason.ToolUse))
	// The same thread after one more turn that produced nothing.
	assert.True(t, f.fetchEnded(t, stopreason.Error).IsError)
}
