// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
)

// An async ask_question node's question (record_answer_only) is read by key
// on a later run of its automation, so it waits on its owner after the chat
// that asked it is archived — a trigger run archives its chat when it
// succeeds. An ask_user async question of an archived chat is not listed.

// askNodeAsync records a pending async ask_question node question under key.
func (c *liveGateChat) askNodeAsync(id, key string) {
	c.t.Helper()
	metadata := `{"type":"ask_user","questions":[{"question":"` + id + `?","options":[{"label":"Approve"},{"label":"Fix"}]}]}`
	owner := "test-user"
	var dedupe *string
	if key != "" {
		dedupe = &key
	}
	if err := createQuestionAnnounced(context.Background(), c.repo, &Question{
		ID: id, ChatID: c.chatID, WorkflowID: c.chatID, TemporalWorkflowID: c.chatID,
		ThreadID: c.chatID, StepID: "ask", Status: QuestionStatusPending,
		Metadata: &metadata, Async: true, OwnerID: &owner, DedupeKey: dedupe,
		RecordAnswerOnly: true, CreatedAt: time.Now(),
	}); err != nil {
		c.t.Fatalf("CreateQuestion(%s): %v", id, err)
	}
}

func (c *liveGateChat) archive() {
	c.t.Helper()
	_, err := c.repo.ORM().Bun().NewRaw(`UPDATE chats SET state = 3 WHERE id = ?`, c.chatID).Exec(context.Background())
	require.NoError(c.t, err)
}

func TestNodeAsyncQuestion_ListedAfterItsChatIsArchived(t *testing.T) {
	t.Parallel()

	c := newLiveGateChat(t, "chat-node-async-archived")
	c.askNodeAsync("q-node", "pr:org/repo#1@abc:review")
	c.askAsync("q-tool", c.chatID, c.chatID)
	c.archive()

	keys := c.inboxQuestionKeys()
	assert.Contains(t, keys, "q-node", "a node-async question stays in the owner's inbox after its chat is archived")
	assert.NotContains(t, keys, "q-tool", "an ask_user async question of an archived chat is not listed")

	// Answered, it leaves the inbox.
	ctx := context.Background()
	qs := store.NewQuestionExtStore(c.repo.ORM())
	ok, err := qs.AnswerPendingQuestion(ctx, "q-node", nil, "test-user", time.Now())
	require.NoError(t, err)
	require.True(t, ok)
	assert.NotContains(t, c.inboxQuestionKeys(), "q-node")
}

func TestNodeAsyncQuestion_KeyedLookupAnswerAndWithdraw(t *testing.T) {
	t.Parallel()

	c := newLiveGateChat(t, "chat-node-async-keyed")
	ctx := context.Background()
	qs := store.NewQuestionExtStore(c.repo.ORM())
	const key = "pr:org/repo#2@def:review"

	none, err := qs.GetQuestionByOwnerKey(ctx, "test-user", key)
	require.NoError(t, err)
	assert.Nil(t, none)

	c.askNodeAsync("q-keyed", key)
	got, err := qs.GetQuestionByOwnerKey(ctx, "test-user", key)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "q-keyed", got.ID)
	assert.True(t, got.RecordAnswerOnly)
	other, err := qs.GetQuestionByOwnerKey(ctx, "another-user", key)
	require.NoError(t, err)
	assert.Nil(t, other, "a key is scoped to its owner")

	// A second question under the same owner and key fails on the unique index.
	owner, dup := "test-user", key
	err = qs.InsertQuestion(ctx, &Question{
		ID: "q-dup", ChatID: c.chatID, WorkflowID: c.chatID, TemporalWorkflowID: c.chatID,
		StepID: "ask", Status: QuestionStatusPending, Async: true, OwnerID: &owner, DedupeKey: &dup,
		RecordAnswerOnly: true, CreatedAt: time.Now(),
	})
	require.Error(t, err)
	assert.Equal(t, store.QuestionConstraintOwnerDedupeKey, orm.ConstraintName(err))

	// The answer is recorded with who gave it; a second answer changes nothing.
	answer := `{"answers":[{"question":"q-keyed?","selected":["Fix"],"freetext":"rename it"}]}`
	ok, err := qs.AnswerPendingQuestion(ctx, "q-keyed", &answer, "answerer", time.Now())
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = qs.AnswerPendingQuestion(ctx, "q-keyed", nil, "late", time.Now())
	require.NoError(t, err)
	assert.False(t, ok)
	got, err = qs.GetQuestion(ctx, "q-keyed")
	require.NoError(t, err)
	require.NotNil(t, got.AnsweredBy)
	assert.Equal(t, "answerer", *got.AnsweredBy)
	assert.Equal(t, answer, *got.ResponseData)

	// An answered question is not withdrawn.
	withdrawn, err := qs.WithdrawPendingAsyncQuestion(ctx, "q-keyed", "moot")
	require.NoError(t, err)
	assert.False(t, withdrawn)

	c.askNodeAsync("q-withdraw", "pr:org/repo#2@old:review")
	withdrawn, err = qs.WithdrawPendingAsyncQuestion(ctx, "q-withdraw", "the head moved")
	require.NoError(t, err)
	assert.True(t, withdrawn)
	got, err = qs.GetQuestion(ctx, "q-withdraw")
	require.NoError(t, err)
	require.NotNil(t, got.WithdrawnReason)
	assert.Equal(t, "the head moved", *got.WithdrawnReason)
	assert.Equal(t, QuestionStatusResolved, got.Status)
}
