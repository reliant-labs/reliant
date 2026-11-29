// Copyright (c) 2025 Reliant Labs
package question

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/questions"
)

// An async ask_question node's question (record_answer_only) is answered by
// recording the answer and who gave it: no thread is messaged and no workflow
// signalled, because the node reads the answer by key on a later run. That
// holds after its chat is archived, and only the owner may answer.

func (f *asyncAnswerFixture) askNodeAsync(t *testing.T, id, key string) {
	t.Helper()
	metadata := `{"type":"ask_user","questions":[{"question":"Merge it?","options":[{"label":"Approve","description":"d"},{"label":"Fix","description":"d"}]}]}`
	owner := "test-user"
	require.NoError(t, questions.NewFromRepo(f.repo).CreateQuestion(context.Background(), &db.Question{
		ID: id, ChatID: f.chatID, WorkflowID: f.chatID, TemporalWorkflowID: f.chatID,
		ThreadID: f.mainID, StepID: "ask", Status: db.QuestionStatusPending,
		Metadata: &metadata, Async: true, OwnerID: &owner, DedupeKey: &key, RecordAnswerOnly: true,
		CreatedAt: time.Now().UTC(),
	}))
}

func TestResolveQuestion_NodeAsyncAnswerIsRecordedAndDeliveredToNobody(t *testing.T) {
	f := newAsyncAnswerFixture(t)
	f.askNodeAsync(t, "q-node", "pr:org/repo#1@abc:review")
	_, err := f.repo.ORM().Bun().NewRaw(`UPDATE chats SET state = 3 WHERE id = ?`, f.chatID).Exec(context.Background())
	require.NoError(t, err, "archive the chat: a trigger run archives its chat when it succeeds")

	// Someone else's question is not found.
	answer := `{"answers":[{"question":"Merge it?","selected":["Fix"],"freetext":"rename the flag"}]}`
	_, err = f.svc.ResolveQuestion(AuthedContext(t, testkit.WithUserID("other-user")), connect.NewRequest(&reliantv1.ResolveQuestionRequest{
		QuestionId: "q-node", Action: "reply", ResponseData: &answer,
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
	assert.Equal(t, db.QuestionStatusPending, f.status(t, "q-node").Status)

	require.NoError(t, f.answer(t, "q-node", answer))
	q := f.status(t, "q-node")
	assert.Equal(t, db.QuestionStatusResolved, q.Status)
	require.NotNil(t, q.ResponseData)
	assert.Equal(t, answer, *q.ResponseData)
	require.NotNil(t, q.AnsweredBy)
	assert.Equal(t, "test-user", *q.AnsweredBy)
	assert.Empty(t, f.messages.mainSends, "no message to the main thread")
	assert.Empty(t, f.messages.agentSends, "no message to any agent")

	// A second answer is refused and changes nothing.
	err = f.answer(t, "q-node", `{"answers":[{"question":"Merge it?","selected":["Approve"]}]}`)
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	assert.Equal(t, answer, *f.status(t, "q-node").ResponseData)
}
