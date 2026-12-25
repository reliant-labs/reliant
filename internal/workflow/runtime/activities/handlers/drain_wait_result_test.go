// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/threads"
)

// A wait's result is attributed in the drain envelope as what it is — the
// server's <wait_result>, naming the wait, how it ended and how long it took
// — never as the user's message or a peer's; its body lands as a visible
// message attributed to the WAIT_RESULT kind.
func TestDrainAgentMessages_WaitResultIsAttributedAsTheWait(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx := context.Background()

	userID := uuid.New().String()
	projectID := uuid.New().String()
	chatID := uuid.New().String()
	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)

	toolCallID := "call-" + uuid.NewString()
	w, _, err := store.InsertWait(ctx, h.Repo().ORM(), &core.Wait{
		ID: "w_" + uuid.NewString(), OrgID: "org-1", UserID: userID, ChatID: chatID, ThreadID: chatID,
		ToolCallID: toolCallID, Title: "PR #1234 merged", Mode: core.WaitModeAny,
		Conditions: json.RawMessage(`[]`), Deadline: time.Now().Add(time.Hour), State: core.WaitOpen,
	}, nil)
	require.NoError(t, err)
	_, err = store.ResolveWait(ctx, h.Repo().ORM(), w.ID, core.WaitOutcomeMet, nil)
	require.NoError(t, err)

	require.NoError(t, store.EnqueueAgentMessage(ctx, h.Repo().ORM(), &db.AgentMessage{
		ID: uuid.NewString(), ChatID: chatID, FromThreadID: chatID, ToThreadID: chatID,
		Kind: core.AgentMessageKindWaitResult, Subject: "Wait resolved: PR #1234 merged",
		Body: "Wait resolved: PR #1234 merged — waited 0s.", ToolCallID: &toolCallID,
		Status: core.AgentMessageStatusQueued, CreatedAt: time.Now().UTC(),
	}))

	act := NewDrainAgentMessagesActivity(DrainAgentMessagesDeps{
		Store:   rowreads.WithRepo(h.Repo()),
		Mailbox: store.NewAgentMessageExtStore(h.Repo().ORM()),
		Threads: threads.New(threads.Deps{
			Repo: rowreads.WithRepo(h.Repo()), Messages: store.NewMessageExtStore(h.Repo().ORM()), Senders: store.NewThreadExtStore(h.Repo().ORM()),
			// This drain only saves messages; it never interrupts or cancels tools.
			Chats: nil, Signaler: &threads.MockTemporalSignaler{}, ToolCanceler: &threads.MockToolCanceler{},
		}),
		Waits: store.NewWaitExtStore(h.Repo().ORM()),
	})
	var output DrainAgentMessagesOutput
	require.NoError(t, h.ExecuteActivity(act.Execute, DrainAgentMessagesInput{ChatID: chatID, Thread: chatID}, &output))
	require.Equal(t, 1, output.Count)

	msgs, err := rowreads.Of(h.Repo()).ListMessages(ctx, chatID, db.MessageListOptions{})
	require.NoError(t, err)
	require.Len(t, msgs, 2, "the hidden envelope, then the result's body")
	contentOf := func(m *db.Message) string {
		blocks, err := rowreads.Of(h.Repo()).ListContentBlocks(ctx, m.ID)
		require.NoError(t, err)
		require.Len(t, blocks, 1)
		return *blocks[0].Content
	}

	envelope := contentOf(msgs[0])
	assert.Contains(t, envelope, `1. <wait_result wait_id="`+w.ID+`" status="met" waited="`)
	assert.NotContains(t, envelope, `from="user"`)

	body := msgs[1]
	assert.Equal(t, "Wait resolved: PR #1234 merged — waited 0s.", contentOf(body))
	assert.Nil(t, body.DisplayStyle, "the result is visible and auditable in the transcript")
	require.NotNil(t, body.SenderKind)
	assert.Equal(t, reliantv1.AgentMessageKind(core.AgentMessageKindWaitResult), *body.SenderKind)
}

// Without the waits store (or when the wait cannot be read) the row is still
// attributed as a wait result, by its queue time.
func TestDrainAgentMessages_WaitResultWithoutItsWaitIsStillAWaitResult(t *testing.T) {
	t.Parallel()

	a := &DrainAgentMessagesActivity{}
	toolCallID := "call-1"
	line := a.waitResultAttribution(context.Background(), &core.AgentMessage{ChatID: "c", ToolCallID: &toolCallID}, "2026-12-16T09:00:00Z")
	assert.Equal(t, `<wait_result queued_at="2026-12-16T09:00:00Z">`, line)
}
