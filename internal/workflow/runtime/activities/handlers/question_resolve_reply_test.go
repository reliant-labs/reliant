// Copyright (c) 2027 Reliant Labs
package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

// A run takes a saved answer at its time limit only with the answer's message in
// the thread. An older server could save the one and stop before the other.
func TestQuestionResolveActivity_AnswersOnlyWithTheMessage(t *testing.T) {
	t.Parallel()
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx := context.Background()
	userID, projectID, chatID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)
	h.CreateTestWorkflow(ctx, chatID, chatID)
	svc := questions.NewFromRepo(h.Repo())
	metadata, answer := `{"type":"ask_user"}`, `{"answers":[{"question":"Which style?","selected":["Bold"]}]}`
	require.NoError(t, svc.CreateQuestion(ctx, &db.Question{ID: "q", ChatID: chatID, WorkflowID: chatID, ThreadID: chatID, StepID: "ask",
		Status: db.QuestionStatusPending, Metadata: &metadata, CreatedAt: time.Now().UTC()}))
	require.NoError(t, svc.ResolveQuestion(ctx, "q", &answer))
	exec := func(query string) {
		_, err := h.Repo().ORM().Exec(ctx, query)
		require.NoError(t, err)
	}
	resolve := func() (QuestionResolveOutput, error) {
		var out QuestionResolveOutput
		err := h.ExecuteActivity(NewQuestionResolveActivity(rowreads.WithRepo(h.Repo()), svc).Execute, QuestionResolveInput{QuestionID: "q"}, &out)
		return out, err
	}

	exec(`ALTER TABLE messages ADD CONSTRAINT no_messages CHECK (false) NOT VALID`)
	_, err := resolve()
	require.Error(t, err)

	exec(`ALTER TABLE messages DROP CONSTRAINT no_messages`)
	for range 2 {
		out, err := resolve()
		require.NoError(t, err)
		require.NotNil(t, out.Answer)
		assert.Equal(t, answer, *out.Answer)
		var texts []string
		require.NoError(t, h.Repo().ORM().Bun().NewRaw(`SELECT b.content FROM messages m JOIN message_content_blocks b ON b.message_id = m.id WHERE m.thread_id = ?`, chatID).Scan(ctx, &texts))
		assert.Equal(t, []string{"Bold"}, texts)
	}
}

// Whatever the failure says, closing a card is tried again.
func TestCardCloseErrorIsRetried(t *testing.T) {
	t.Parallel()
	_, retry := (&cardCloseError{assert.AnError}).RetryAfter()
	assert.True(t, retry)
	assert.ErrorIs(t, &cardCloseError{assert.AnError}, assert.AnError)
}
