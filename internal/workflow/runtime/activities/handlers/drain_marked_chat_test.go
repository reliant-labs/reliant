// Copyright (c) 2026 Reliant Labs

package handlers

import (
	"context"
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
)

// In a chat started from an end user's run, a file a person queued with their
// message is delivered with it, and one another thread's message names is not.
func TestDrainAgentMessages_MarkedChatTakesAPersonsFile(t *testing.T) {
	t.Parallel()
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx := context.Background()
	userID, projectID, chatID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)
	_, err := h.Repo().ORM().Bun().NewRaw(`INSERT INTO trigger_events (id, user_id, kind, dedupe_key, occurred_at, outcome, chat_id, payload)
		VALUES (?0, ?1, 'workflow_event', ?0, NOW(), 'launched', ?2, ?3::jsonb)`,
		uuid.NewString(), userID, chatID, `{"`+core.PayloadEndUserRun+`": true}`).Exec(ctx)
	require.NoError(t, err)

	file := func() string {
		att := &db.Attachment{ID: uuid.NewString(), UserID: userID, Filename: "a.png", MimeType: "image/png",
			AttachmentType: "image", FilePath: "a.png", Content: []byte("png")}
		require.NoError(t, rowreads.Of(h.Repo()).CreateAttachment(ctx, att))
		return att.ID
	}
	persons, others := file(), file()
	for i, m := range []struct {
		kind core.AgentMessageKind
		id   string
	}{{core.AgentMessageKindHumanMessage, persons}, {core.AgentMessageKindMessage, others}} {
		require.NoError(t, store.EnqueueAgentMessage(ctx, h.Repo().ORM(), &db.AgentMessage{
			ID: uuid.NewString(), ChatID: chatID, FromThreadID: "0", ToThreadID: chatID, Kind: m.kind,
			Body: "look", Attachments: []string{m.id}, Status: core.AgentMessageStatusQueued,
			CreatedAt: time.Now().UTC().Add(time.Duration(i) * time.Millisecond),
		}))
	}

	var output DrainAgentMessagesOutput
	require.NoError(t, h.ExecuteActivity(newDrainTestActivity(h).Execute,
		DrainAgentMessagesInput{ChatID: chatID, Thread: chatID}, &output))

	var held []string
	messages, err := rowreads.Of(h.Repo()).ListMessages(ctx, chatID, db.MessageListOptions{})
	require.NoError(t, err)
	for _, message := range messages {
		blocks, err := rowreads.Of(h.Repo()).ListContentBlocks(ctx, message.ID)
		require.NoError(t, err)
		for _, b := range blocks {
			if b.BlockType == reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE && b.Content != nil {
				held = append(held, *b.Content)
			}
		}
	}
	assert.Equal(t, []string{persons}, held)
}

// An id a tool reports in its result joins the result only when the chat may
// take it by id, which in such a chat is not every file of its owner.
func TestMarkedChatToolReportedFile(t *testing.T) {
	t.Parallel()
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx := context.Background()
	userID, projectID, chatID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)
	_, err := h.Repo().ORM().Bun().NewRaw(`INSERT INTO trigger_events (id, user_id, kind, dedupe_key, occurred_at, outcome, chat_id, payload)
		VALUES (?0, ?1, 'workflow_event', ?0, NOW(), 'launched', ?2, ?3::jsonb)`,
		uuid.NewString(), userID, chatID, `{"`+core.PayloadEndUserRun+`": true}`).Exec(ctx)
	require.NoError(t, err)

	file := func(madeIn *string) string {
		att := &db.Attachment{ID: uuid.NewString(), UserID: userID, Filename: "a.png", MimeType: "image/png",
			AttachmentType: "image", FilePath: "a.png", Content: []byte("png"), MadeInChatID: madeIn}
		require.NoError(t, rowreads.Of(h.Repo()).CreateAttachment(ctx, att))
		return att.ID
	}
	own, other := file(&chatID), file(nil)

	a := &ExecuteToolsActivity{repo: rowreads.WithRepo(h.Repo())}
	tec := &toolExecutionContext{toolName: "generate_image", chatID: chatID}
	for range 2 {
		_, ids := a.persistToolMedia(ctx, tec, "Generated.", nil, []string{own, other})
		assert.Equal(t, []string{own}, ids)
	}
}
