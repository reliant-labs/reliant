// Copyright (c) 2025 Reliant Labs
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
	"github.com/reliant-labs/reliant/internal/threads"
)

// createTranscriptMessage is createMessageWithParts for a TRANSCRIPT row: a
// voice call's spoken turn, as ChatService.AppendVoiceTranscript saves it.
func createTranscriptMessage(t *testing.T, repo *db.TestDB, chatID, threadID, contextWindowID string, ordinal int64, role reliantv1.MessageRole, text string) {
	t.Helper()
	ctx := context.Background()
	_, seq, err := messagewrite.Over(repo).AllocateMessageOrder(ctx, threadID, chatID)
	require.NoError(t, err)
	style := reliantv1.DisplayStyle_DISPLAY_STYLE_TRANSCRIPT
	msg := &db.Message{
		ID: uuid.NewString(), ChatID: chatID, Ordinal: ordinal, Seq: seq,
		ThreadID: threadID, ContextWindowID: contextWindowID, Role: role, DisplayStyle: &style,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	require.NoError(t, messagewrite.Over(repo).CreateMessage(ctx, msg))
	require.NoError(t, messagewrite.Over(repo).CreateContentBlock(ctx, &db.MessageContentBlock{
		ID: uuid.NewString(), MessageID: msg.ID, BlockType: reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TEXT,
		Content: &text, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}))
}

// A voice call's transcript is written into the root thread while the chat's
// agent may be mid-turn, so a spoken turn can land between a tool call and its
// result, and another after the agent's last reply. Prompt assembly leaves
// every TRANSCRIPT row out: the model sees its own conversation, paired and
// unrepaired, and never a word of the call.
func TestLoadMessagesForLLM_LeavesOutVoiceTranscript(t *testing.T) {
	testkit.Slow(t, "runs workflow activities against pgtest's Postgres")
	t.Parallel()

	repo, cleanup := setupTestRepoWithCleanup(t)
	defer cleanup()
	ctx := context.Background()

	chatID := createTestChatForConversation(t, repo)
	threadID, cw := createThreadWithContextWindow(t, repo, chatID, nil, nil, nil, 0)

	createMessageWithParts(t, repo, chatID, threadID, cw, 1, reliantv1.MessageRole_MESSAGE_ROLE_USER, "Spawn a reviewer")
	createTranscriptMessage(t, repo, chatID, threadID, cw, 2, reliantv1.MessageRole_MESSAGE_ROLE_USER, "spoken: check the build too")
	createMessageWithToolCall(t, repo, chatID, threadID, cw, 3, "call_spawn", "spawn", `{"task":"review"}`)
	createTranscriptMessage(t, repo, chatID, threadID, cw, 4, reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT, "spoken: on it —")
	createTranscriptMessage(t, repo, chatID, threadID, cw, 5, reliantv1.MessageRole_MESSAGE_ROLE_USER, "spoken: thanks")
	createMessageWithToolResult(t, repo, chatID, threadID, cw, 6, "call_spawn", "agent started")
	createMessageWithParts(t, repo, chatID, threadID, cw, 7, reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT, "Reviewer started.")
	createTranscriptMessage(t, repo, chatID, threadID, cw, 8, reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT, "spoken: the reviewer is running")

	messages, err := LoadMessagesForLLM(ctx, rowreads.WithRepo(repo), toolCallsOf(repo), chatID, threadID, nil)
	require.NoError(t, err)
	require.Len(t, messages, 4, "user, tool call, its result, the reply: no transcript row, no synthesized result")
	assert.Empty(t, ValidateToolPairing(messages))
	assert.Equal(t, "Spawn a reviewer", messages[0].Content().Text)
	require.Len(t, messages[1].ToolCalls(), 1)
	require.Len(t, messages[2].ToolResults(), 1)
	assert.Equal(t, "agent started", messages[2].ToolResults()[0].Content,
		"the real result, not the interrupted placeholder repair would write for a call it thought orphaned")
	assert.Equal(t, "Reviewer started.", messages[3].Content().Text)

	// The thread's outcome is its agent's last reply, not what the voice
	// agent said aloud after it.
	last, err := threads.New(threads.Deps{Repo: rowreads.WithRepo(repo), Chats: nil, Messages: nil, Senders: nil, Signaler: nil, ToolCanceler: nil}).LastAssistantMessage(ctx, threadID)
	require.NoError(t, err)
	require.True(t, last.Found)
	assert.Equal(t, "Reviewer started.", last.Content)
}
