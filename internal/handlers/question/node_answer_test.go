// Copyright (c) 2026 Reliant Labs
package question

import (
	"context"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
)

// A node's on_answer: continue question records its answer before the message
// that makes a run read it is sent, and owes that message until the chat takes
// it (node_answer.go).

const (
	fixAnswer     = `{"answers":[{"question":"Merge it?","selected":["Fix"]}]}`
	approveAnswer = `{"answers":[{"question":"Merge it?","selected":["Approve"]}]}`
)

// owed reports whether the question's answer is still to be sent.
func (f *asyncAnswerFixture) owed(t *testing.T, id string) bool {
	t.Helper()
	var owed bool
	require.NoError(t, f.repo.ORM().Bun().NewRaw(
		`SELECT answer_delivery_due_at IS NOT NULL FROM questions WHERE id = ?`, id).Scan(context.Background(), &owed))
	return owed
}

// due makes every owed answer due now.
func (f *asyncAnswerFixture) due(t *testing.T) {
	t.Helper()
	_, err := f.repo.ORM().Bun().NewRaw(
		`UPDATE questions SET answer_delivery_due_at = now() - interval '1 second' WHERE answer_delivery_due_at IS NOT NULL`).Exec(context.Background())
	require.NoError(t, err)
}

func (f *asyncAnswerFixture) deliverOwed(t *testing.T) int {
	t.Helper()
	sent, err := f.svc.DeliverOwedAnswers(context.Background())
	require.NoError(t, err)
	return sent
}

// A run the message starts reads the question the moment it starts: by then it
// is answered with the choice.
func TestNodeAnswer_IsRecordedBeforeItIsSent(t *testing.T) {
	f := newAsyncAnswerFixture(t)
	f.askNodeContinue(t, "q-order", "k-order")
	var seen []*db.Question
	f.messages.onMain = func(context.Context, *reliantv1.SendMessageRequest) error {
		seen = append(seen, f.status(t, "q-order"))
		return nil
	}

	require.NoError(t, f.answer(t, "q-order", fixAnswer))

	require.Len(t, seen, 1)
	assert.Equal(t, db.QuestionStatusResolved, seen[0].Status)
	require.NotNil(t, seen[0].ResponseData)
	assert.Equal(t, fixAnswer, *seen[0].ResponseData)
	assert.False(t, f.owed(t, "q-order"), "sent, so nothing is owed")
}

// The send fails after the answer is recorded: the person's answer stands, and
// the message is sent later, once.
func TestNodeAnswer_AFailedSendIsDeliveredLaterOnce(t *testing.T) {
	f := newAsyncAnswerFixture(t)
	f.askNodeContinue(t, "q-retry", "k-retry")
	f.messages.mainErr = svcerr.Unavailable("temporal is away")

	require.NoError(t, f.answer(t, "q-retry", fixAnswer), "the answer is accepted")
	q := f.status(t, "q-retry")
	assert.Equal(t, db.QuestionStatusResolved, q.Status)
	assert.True(t, f.owed(t, "q-retry"))
	require.Len(t, f.messages.mainSends, 1)

	assert.Zero(t, f.deliverOwed(t), "not due yet")
	f.messages.mainErr = nil
	f.due(t)
	assert.Equal(t, 1, f.deliverOwed(t))
	f.due(t)
	assert.Zero(t, f.deliverOwed(t), "settled")

	require.Len(t, f.messages.mainSends, 2)
	assert.Equal(t, f.messages.mainSends[0].GetClientMessageId(), f.messages.mainSends[1].GetClientMessageId(),
		"the same message, so one the first attempt wrote is not written again")
	assert.True(t, f.messages.continuesRun[1], "and it still asks the run to act on it")
	assert.False(t, f.owed(t, "q-retry"))
}

// The process dies between recording and sending: the reconciler sends it.
func TestNodeAnswer_AnAnswerRecordedAndNeverSentIsDelivered(t *testing.T) {
	f := newAsyncAnswerFixture(t)
	f.askNodeContinue(t, "q-crash", "k-crash")
	recorded, err := f.svc.deps.Resolver.AnswerQuestionOwingDelivery(context.Background(), "q-crash",
		proto.String(fixAnswer), "", true, "", 0)
	require.NoError(t, err)
	require.True(t, recorded)
	f.due(t)

	assert.Equal(t, 1, f.deliverOwed(t))
	require.Len(t, f.messages.mainSends, 1)
	assert.Contains(t, f.messages.mainSends[0].GetMessages()[0].GetContent(), "A: Fix")
	assert.False(t, f.owed(t, "q-crash"))
}

// A send the chat refuses leaves the question unanswered, so it can be
// answered again, and tells the person why.
func TestNodeAnswer_ARefusedSendLeavesTheQuestionPending(t *testing.T) {
	f := newAsyncAnswerFixture(t)
	f.askNodeContinue(t, "q-refused", "k-refused")
	f.messages.mainErr = svcerr.FailedPrecondition("the chat cannot take a message")

	err := f.answer(t, "q-refused", fixAnswer)
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	q := f.status(t, "q-refused")
	assert.Equal(t, db.QuestionStatusPending, q.Status)
	assert.Nil(t, q.ResponseData)
	assert.False(t, f.owed(t, "q-refused"))

	f.messages.mainErr = nil
	require.NoError(t, f.answer(t, "q-refused", approveAnswer))
	assert.Equal(t, approveAnswer, *f.status(t, "q-refused").ResponseData)
}

// A send that fails as a refusal after writing its message keeps the answer:
// reopening the question would leave a message that says it was answered.
func TestNodeAnswer_ARefusalAfterTheMessageWasWrittenKeepsTheAnswer(t *testing.T) {
	f := newAsyncAnswerFixture(t)
	f.askNodeContinue(t, "q-written", "k-written")
	f.messages.mainErr = svcerr.FailedPrecondition("the run could not be started")
	f.messages.written = true

	require.NoError(t, f.answer(t, "q-written", fixAnswer))
	assert.Equal(t, db.QuestionStatusResolved, f.status(t, "q-written").Status)
	assert.True(t, f.owed(t, "q-written"), "what is left of the send is still owed")
}

// Two answers at once: one is recorded and only that one is sent.
func TestNodeAnswer_OfTwoAnswersOneWinsAndIsTheOnlyOneSent(t *testing.T) {
	f := newAsyncAnswerFixture(t)
	f.askNodeContinue(t, "q-race", "k-race")

	answers := []string{fixAnswer, approveAnswer}
	errs := make([]error, len(answers))
	var wg sync.WaitGroup
	for i, a := range answers {
		wg.Go(func() { errs[i] = f.answer(t, "q-race", a) })
	}
	wg.Wait()

	winner := 0
	if errs[0] != nil {
		winner = 1
	}
	require.NoError(t, errs[winner])
	require.Error(t, errs[1-winner])
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(errs[1-winner]))
	assert.ErrorContains(t, errs[1-winner], "already resolved")
	assert.Equal(t, answers[winner], *f.status(t, "q-race").ResponseData)
	require.Len(t, f.messages.mainSends, 1)
}

// The same answer sent again succeeds and sends nothing more; while the first
// is still being sent the repeat completes it.
func TestNodeAnswer_TheSameAnswerTwiceSucceeds(t *testing.T) {
	f := newAsyncAnswerFixture(t)
	f.askNodeContinue(t, "q-twice", "k-twice")
	require.NoError(t, f.answer(t, "q-twice", fixAnswer))
	require.NoError(t, f.answer(t, "q-twice", fixAnswer))
	require.Len(t, f.messages.mainSends, 1)

	f.askNodeContinue(t, "q-owed", "k-owed")
	f.messages.mainErr = svcerr.Unavailable("temporal is away")
	require.NoError(t, f.answer(t, "q-owed", fixAnswer))
	f.messages.mainErr = nil
	require.NoError(t, f.answer(t, "q-owed", fixAnswer))
	assert.False(t, f.owed(t, "q-owed"))
	require.Len(t, f.messages.mainSends, 3)

	// Someone else's same choice is not a repeat of it.
	_, err := f.svc.ResolveQuestion(AuthedContext(t, testkit.WithUserID("other-user")), connect.NewRequest(&reliantv1.ResolveQuestionRequest{
		QuestionId: "q-owed", Action: "reply", ResponseData: proto.String(fixAnswer),
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
}

// A send made later is made as the person who answered, with the standing a
// person's answer has.
func TestNodeAnswer_ALaterSendIsMadeAsTheAnswerer(t *testing.T) {
	f := newAsyncAnswerFixture(t)
	f.askNodeContinue(t, "q-as", "k-as")
	f.messages.mainErr = svcerr.Unavailable("temporal is away")
	_, err := f.svc.ResolveQuestion(auth.WithCredential(AuthedContext(t), auth.CredentialSession), connect.NewRequest(&reliantv1.ResolveQuestionRequest{
		QuestionId: "q-as", Action: "reply", ResponseData: proto.String(fixAnswer),
	}))
	require.NoError(t, err)

	var sender string
	var personErr error
	f.messages.mainErr = nil
	f.messages.onMain = func(ctx context.Context, _ *reliantv1.SendMessageRequest) error {
		sender = auth.MustGetUserID(ctx)
		personErr = auth.RequirePerson(ctx, "answer")
		return nil
	}
	f.due(t)
	require.Equal(t, 1, f.deliverOwed(t))
	assert.Equal(t, "test-user", sender)
	assert.NoError(t, personErr)
}
