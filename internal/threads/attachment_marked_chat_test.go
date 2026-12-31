// Copyright (c) 2026 Reliant Labs

package threads

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// markedChat is a chat started from an end user's run, with one thread.
func (h *testHelper) markedChat() (chatID, threadID string) {
	h.t.Helper()
	chatID, threadID = h.endUserChat("")
	_, err := h.repo.ORM().Bun().NewRaw(`INSERT INTO trigger_events (id, user_id, kind, dedupe_key, occurred_at, outcome, chat_id, payload)
		VALUES (?0, ?1, 'workflow_event', ?0, NOW(), 'launched', ?2, ?3::jsonb)`,
		uuid.NewString(), testChatOwner, chatID, `{"`+core.PayloadEndUserRun+`": true}`).Exec(context.Background())
	require.NoError(h.t, err)
	return chatID, threadID
}

// A message a run writes in a marked chat does not take a file another chat
// made. One a person queued with the file does.
func TestAttachments_AMarkedChatsMessages(t *testing.T) {
	t.Parallel()
	h := newTestHelper(t)
	defer h.Close()
	maker, _ := h.endUserChat("")
	chat, thread := h.markedChat()
	own, other := h.runFile(chat), h.runFile(maker)

	for range 2 {
		user, tool := h.saveUser(chat, thread, other), h.saveToolResult(chat, thread, other)
		require.Len(t, user, 1)
		require.Equal(t, core.UnavailableAttachmentNote(other), *user[0].Content)
		require.Len(t, tool, 1)
		require.Equal(t, "done\n\n"+core.UnavailableAttachmentNote(other), *tool[0].Content)
	}
	requireBlock(t, h.saveUser(chat, thread, own), blockImage, own)
	requireBlock(t, h.saveToolResult(chat, thread, own), blockImage, own)

	res, err := h.svc.SaveMessage(context.Background(), SaveMessageOpts{ChatID: chat, Thread: thread,
		Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), Attachments: []string{other}, AttachedByAPerson: true})
	require.NoError(t, err)
	requireBlock(t, h.blocks(res.MessageID), blockImage, other)

	// The history now holds it, so a run may name it.
	requireBlock(t, h.saveToolResult(chat, thread, other), blockImage, other)
}
