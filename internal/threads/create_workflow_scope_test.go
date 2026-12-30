package threads

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
)

// A workflow is created on a thread of its chat, or on a new one. A thread
// forks from a chat of the same owner: a branch does, and nothing else.
func TestCreateWorkflowWithThread_WithinTheChatAndItsOwner(t *testing.T) {
	t.Parallel()
	h := newTestHelper(t)
	defer h.Close()
	ctx := context.Background()
	source, cw := h.createThread(uuid.NewString(), h.chatID)
	message := uuid.NewString()
	h.addMessageWithID(message, h.chatID, source.ID, cw.ID, 0, 1)
	otherChat := h.createChat("")
	create := func(chatID string, set func(*CreateWorkflowWithThreadOpts)) (string, error) {
		id := uuid.NewString()
		opts := CreateWorkflowWithThreadOpts{ThreadID: id, ChatID: chatID}
		set(&opts)
		opts.Workflow = &db.Workflow{ID: id, ChatID: chatID, WorkflowName: "builtin://agent", Thread: opts.ThreadID, Status: db.Active(), CreatedAt: time.Now().UTC()}
		_, _, _, err := h.svc.CreateWorkflowWithThread(ctx, opts)
		return id, err
	}
	requireNone := func(id string) {
		t.Helper()
		var n int
		require.NoError(t, h.repo.ORM().QueryRow(ctx, `SELECT (SELECT count(*) FROM workflows WHERE id = $1) + (SELECT count(*) FROM threads WHERE id = $1)`, id).Scan(&n))
		require.Zero(t, n)
	}
	onSource := func(o *CreateWorkflowWithThreadOpts) { o.ThreadID = source.ID }
	forks := map[string]func(*CreateWorkflowWithThreadOpts){
		"message": func(o *CreateWorkflowWithThreadOpts) { o.ForkFromMessage = &message },
		"thread":  func(o *CreateWorkflowWithThreadOpts) { o.ForkFromThread = &source.ID },
	}

	id, err := create(otherChat, onSource)
	require.ErrorContains(t, err, "thread "+source.ID+" not found in chat "+otherChat)
	requireNone(id)
	id, err = create(h.chatID, onSource)
	require.NoError(t, err)
	row, err := store.GetThread(ctx, h.repo.ORM(), source.ID)
	require.NoError(t, err)
	require.Equal(t, id, *row.WorkflowID)

	for name, from := range forks {
		_, err := create(h.chatID, from)
		require.NoError(t, err, "%s: inside the chat", name)
		_, err = create(otherChat, from)
		require.NoError(t, err, "%s: into another chat of the owner", name)
	}
	_, err = h.repo.ORM().Exec(ctx, `UPDATE chats SET user_id = 'someone-else' WHERE id = $1`, otherChat)
	require.NoError(t, err)
	for name, from := range forks {
		id, err := create(otherChat, from)
		require.True(t, svcerr.IsPermissionDenied(err), "%s: %v", name, err)
		requireNone(id)
	}
}
