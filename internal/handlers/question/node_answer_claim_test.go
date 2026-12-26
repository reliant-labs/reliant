// Copyright (c) 2026 Reliant Labs
package question

import (
	"context"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// A node's on_answer: continue question beside the claim an agent's async
// question is answered under (async_answer.go) and the withdrawal that claim
// keeps out.

func (f *asyncAnswerFixture) withdraw(t *testing.T, id string) bool {
	t.Helper()
	withdrawn, err := questions.NewFromRepo(f.repo).WithdrawQuestion(context.Background(), id, "the head moved on")
	require.NoError(t, err)
	return withdrawn
}

func (f *asyncAnswerFixture) claimed(t *testing.T, id string) bool {
	t.Helper()
	var claimed bool
	require.NoError(t, f.repo.ORM().Bun().NewRaw(
		`SELECT answer_claim_token IS NOT NULL FROM questions WHERE id = ?`, id).Scan(context.Background(), &claimed))
	return claimed
}

// The answer is recorded before its message is written, so the message is not
// written under a claim: a fence admits writes only while the question is
// pending.
func TestNodeAnswer_ItsSendCarriesNoAnswerFence(t *testing.T) {
	f := newAsyncAnswerFixture(t)
	f.askNodeContinue(t, "q-fence", "k-fence")
	var fenced, claimed []bool
	f.messages.onMain = func(ctx context.Context, _ *reliantv1.SendMessageRequest) error {
		_, ok := core.AnswerFenceFrom(ctx)
		fenced = append(fenced, ok)
		claimed = append(claimed, f.claimed(t, "q-fence"))
		return nil
	}

	require.NoError(t, f.answer(t, "q-fence", fixAnswer))

	assert.Equal(t, []bool{false}, fenced)
	assert.Equal(t, []bool{false}, claimed)
}

// An answer and a withdrawal at once: one wins, and a withdrawn question's
// answer is told so and sends nothing.
func TestNodeAnswer_AnswerAndWithdrawalHaveOneWinner(t *testing.T) {
	f := newAsyncAnswerFixture(t)
	for _, id := range []string{"q-w1", "q-w2", "q-w3", "q-w4"} {
		f.askNodeContinue(t, id, "k-"+id)
		before := len(f.messages.mainSends)
		var answerErr error
		var withdrawn bool
		var wg sync.WaitGroup
		wg.Go(func() { answerErr = f.answer(t, id, fixAnswer) })
		wg.Go(func() { withdrawn = f.withdraw(t, id) })
		wg.Wait()

		q := f.status(t, id)
		require.Equal(t, db.QuestionStatusResolved, q.Status)
		if withdrawn {
			require.Error(t, answerErr)
			assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(answerErr))
			assert.Nil(t, q.ResponseData)
			assert.Len(t, f.messages.mainSends, before)
			continue
		}
		require.NoError(t, answerErr)
		assert.Nil(t, q.WithdrawnReason)
		assert.Len(t, f.messages.mainSends, before+1)
	}
}

// A withdrawal while the recorded answer is being sent does nothing: the
// answer stands.
func TestNodeAnswer_AWithdrawalDuringTheSendLoses(t *testing.T) {
	f := newAsyncAnswerFixture(t)
	f.askNodeContinue(t, "q-mid", "k-mid")
	var withdrawn []bool
	f.messages.onMain = func(context.Context, *reliantv1.SendMessageRequest) error {
		withdrawn = append(withdrawn, f.withdraw(t, "q-mid"))
		return nil
	}

	require.NoError(t, f.answer(t, "q-mid", fixAnswer))

	assert.Equal(t, []bool{false}, withdrawn)
	assert.Nil(t, f.status(t, "q-mid").WithdrawnReason)
	assert.Equal(t, fixAnswer, *f.status(t, "q-mid").ResponseData)
}

// A question a refused send reopened is pending in every respect: it can be
// withdrawn, and then neither an answer nor the reconciler sends anything.
func TestNodeAnswer_AReopenedQuestionCanBeWithdrawn(t *testing.T) {
	f := newAsyncAnswerFixture(t)
	f.askNodeContinue(t, "q-reopen", "k-reopen")
	f.messages.mainErr = svcerr.FailedPrecondition("the chat cannot take a message")
	require.Error(t, f.answer(t, "q-reopen", fixAnswer))
	f.messages.mainErr = nil

	require.True(t, f.withdraw(t, "q-reopen"))

	err := f.answer(t, "q-reopen", fixAnswer)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%v", err)
	f.due(t)
	assert.Zero(t, f.deliverOwed(t))
	assert.Len(t, f.messages.mainSends, 1, "only the refused one")
	assert.False(t, f.owed(t, "q-reopen"))
}

// A server that predates this path answers a node's question as an agent's:
// it claims it. One whose request ended there leaves a claim that keeps the
// question from being recorded or withdrawn, so the next answer settles it.
func TestNodeAnswer_AClaimAnOlderServerLeftIsSettled(t *testing.T) {
	claimedByOlder := func(t *testing.T) *asyncAnswerFixture {
		t.Helper()
		f := newAsyncAnswerFixture(t)
		f.askNodeContinue(t, "q-old", "k-old")
		approve := approveAnswer
		token, err := questions.NewFromRepo(f.repo).ClaimAsyncAnswer(context.Background(), "q-old", "test-user", &approve)
		require.NoError(t, err)
		require.NotEmpty(t, token)
		require.False(t, f.withdraw(t, "q-old"), "claimed, it cannot be withdrawn")
		return f
	}

	t.Run("its message was never written", func(t *testing.T) {
		f := claimedByOlder(t)
		var statusAtSend []int
		f.messages.onMain = func(context.Context, *reliantv1.SendMessageRequest) error {
			statusAtSend = append(statusAtSend, f.status(t, "q-old").Status)
			return nil
		}

		require.NoError(t, f.answer(t, "q-old", fixAnswer))

		assert.Equal(t, []int{db.QuestionStatusResolved}, statusAtSend, "recorded before the chat is told")

		q := f.status(t, "q-old")
		assert.Equal(t, db.QuestionStatusResolved, q.Status)
		assert.Equal(t, fixAnswer, *q.ResponseData)
		assert.Len(t, f.messages.mainSends, 1)
		assert.False(t, f.claimed(t, "q-old"))
	})

	t.Run("its request is still delivering", func(t *testing.T) {
		f := claimedByOlder(t)
		release, err := questions.NewFromRepo(f.repo).LockAsyncAnswer(context.Background(), "q-old")
		require.NoError(t, err)
		defer release()

		err = f.answer(t, "q-old", fixAnswer)

		assert.Equal(t, connect.CodeUnavailable, svcerr.Code(err), "%v", err)
		assert.True(t, f.claimed(t, "q-old"), "its claim is left to it")
		assert.Empty(t, f.messages.mainSends)
	})

	t.Run("its message was written", func(t *testing.T) {
		f := claimedByOlder(t)
		body := asyncAnswerBody("q-old", formatAsyncAnswer(f.status(t, "q-old").Metadata, approveAnswer), false)
		_, err := rowreads.Of(f.repo).CreateThread(context.Background(), &db.Thread{
			ID: f.mainID, ChatID: f.chatID, Status: db.ThreadStatusRunning, CreatedAt: time.Now(),
		})
		require.NoError(t, err)
		mailbox := agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(f.repo.ORM()), Announcer: chatupdates.Over(f.repo)})
		_, err = mailbox.EnqueueAgentMessageOnce(context.Background(), &db.AgentMessage{
			ID: asyncAnswerMessageID("q-old", f.mainID, body), FromThreadID: f.mainID, ChatID: f.chatID, ToThreadID: f.mainID,
			Kind: core.AgentMessageKindHumanMessage, Body: body,
			Status: core.AgentMessageStatusQueued, CreatedAt: time.Now(),
		})
		require.NoError(t, err)

		err = f.answer(t, "q-old", fixAnswer)

		assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%v", err)
		q := f.status(t, "q-old")
		assert.Equal(t, db.QuestionStatusResolved, q.Status)
		assert.Equal(t, approveAnswer, *q.ResponseData, "the answer the chat was told")
		assert.Empty(t, f.messages.mainSends)
	})
}

// landingMessenger (async_answer_claim_test.go) sends agents' answers, which
// never ask these: only a node question's owed send does.
func (*landingMessenger) CurrentRunID(context.Context, *db.Chat) string { return "" }

func (*landingMessenger) SendWritten(context.Context, *db.Chat, string) (bool, error) {
	return false, nil
}
