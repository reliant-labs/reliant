package threads

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// A message is saved to a thread of its own chat, or not at all. A thread
// whose parent is in another chat (a branch's) is its own chat's.
func TestSaveMessage_ThreadIsTheChatsOwn(t *testing.T) {
	t.Parallel()
	h := newTestHelper(t)
	defer h.Close()
	ctx := context.Background()
	other := h.createChat("")
	thread, _ := h.createThread(h.chatID+"-own", h.chatID)
	branch, _ := h.createThread(other+"-branch", other)
	_, err := h.repo.ORM().Exec(ctx, `UPDATE threads SET parent_thread_id = $1 WHERE id = $2`, thread.ID, branch.ID)
	require.NoError(t, err)
	save := func(chatID, threadID string) error {
		_, err := h.svc.SaveMessage(ctx, SaveMessageOpts{ChatID: chatID, Thread: threadID, Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), Content: "hi"})
		return err
	}

	require.ErrorContains(t, save(other, thread.ID), "not found in chat")
	var saved int
	require.NoError(t, h.repo.ORM().QueryRow(ctx, `SELECT count(*) FROM messages WHERE thread_id = $1`, thread.ID).Scan(&saved))
	require.Zero(t, saved)

	require.NoError(t, save(h.chatID, thread.ID))
	require.NoError(t, save(other, branch.ID))
}
