// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

// A working agent hears what was said in a voice call at its next turn
// boundary, with the mail that boundary delivers: after the tool result the
// lines were spoken around, before the envelope, once.
func TestDrainAgentMessages_DeliversWhatWasSaidInACall(t *testing.T) {
	testkit.Slow(t, "runs workflow activities against pgtest's Postgres")
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx := context.Background()
	repo := h.Repo()
	userID, projectID, chatID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)
	threadID, cw := createThreadWithContextWindow(t, repo, chatID, nil, nil, nil, 0)

	writer := messagewrite.Over(repo)
	speak := func(role reliantv1.MessageRole, text string) {
		t.Helper()
		style := int32(reliantv1.DisplayStyle_DISPLAY_STYLE_TRANSCRIPT)
		_, _, err := writer.SaveMessageToThreadOnce(ctx, chatID, threadID, int32(role), text, nil, nil, &style, uuid.NewString())
		require.NoError(t, err)
	}
	createMessageWithParts(t, repo, chatID, threadID, cw, 0, reliantv1.MessageRole_MESSAGE_ROLE_USER, "run the tests")
	createMessageWithToolCall(t, repo, chatID, threadID, cw, 1, "call_1", "shell", `{"command":"go test ./..."}`)
	speak(reliantv1.MessageRole_MESSAGE_ROLE_USER, "Leave the flaky one alone")
	createMessageWithToolResult(t, repo, chatID, threadID, cw, 3, "call_1", "ok")
	speak(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT, "Okay, I'll leave it.")

	from, sent := uuid.NewString(), time.Date(2026, 12, 22, 15, 4, 5, 0, time.UTC)
	_, err := rowreads.Of(repo).CreateThread(ctx, &db.Thread{ID: from, ChatID: chatID})
	require.NoError(t, err)
	enqueueDrainTestMessage(t, repo, chatID, from, threadID, "tests are green", sent)
	drain := func() {
		t.Helper()
		var out DrainAgentMessagesOutput
		require.NoError(t, h.ExecuteActivity(newDrainTestActivity(h).Execute, DrainAgentMessagesInput{ChatID: chatID, Thread: threadID}, &out))
		require.Equal(t, 1, out.Count)
	}
	drain()

	history, err := LoadMessagesForLLM(ctx, rowreads.WithRepo(repo), toolCallsOf(repo), chatID, threadID, nil)
	require.NoError(t, err)
	require.Len(t, history, 6)
	assert.Empty(t, ValidateToolPairing(history))
	assert.Len(t, history[2].ToolResults(), 1, "the result still answers its call directly")
	assert.Contains(t, history[3].Content().Text, "User: Leave the flaky one alone\nVoice assistant: Okay, I'll leave it.\n")
	assert.Contains(t, history[4].Content().Text, "1 message queued")
	assert.Equal(t, "tests are green", history[5].Content().Text)

	enqueueDrainTestMessage(t, repo, chatID, from, threadID, "anything else?", sent.Add(time.Minute))
	drain()
	again, err := LoadMessagesForLLM(ctx, rowreads.WithRepo(repo), toolCallsOf(repo), chatID, threadID, nil)
	require.NoError(t, err)
	assert.Len(t, again, 8, "an envelope and a body: the lines were given already")
}
