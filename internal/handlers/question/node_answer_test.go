// Copyright (c) 2026 Reliant Labs
package question

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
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
		proto.String(fixAnswer), "", true, 0)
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

// Two answers at once: both read the question pending, one is recorded and
// only that one is sent.
func TestNodeAnswer_OfTwoAnswersOneWinsAndIsTheOnlyOneSent(t *testing.T) {
	f := newAsyncAnswerFixture(t)
	f.askNodeContinue(t, "q-race", "k-race")
	var second error
	f.beforeRecord(func() { second = f.answer(t, "q-race", approveAnswer) })

	first := f.answer(t, "q-race", fixAnswer)

	require.NoError(t, second, "it is recorded while the first is on its way")
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(first), "%v", first)
	assert.ErrorContains(t, first, "already resolved")
	assert.Equal(t, approveAnswer, *f.status(t, "q-race").ResponseData)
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

// An answer software gives with the owner's account (the command-line login),
// or an app's end user gives through its account, is sent as that account's
// and nobody's in person, so the run that acts on it stays unattended.
func TestNodeAnswer_OnlyAPersonsAnswerIsSentAsOne(t *testing.T) {
	software := func(ctx context.Context) context.Context {
		return auth.WithCredential(ctx, auth.CredentialAccessToken)
	}
	for _, tc := range []struct {
		name   string
		answer func(t *testing.T, f *asyncAnswerFixture) error
		person bool
	}{
		{name: "the owner", person: true, answer: func(t *testing.T, f *asyncAnswerFixture) error {
			return f.answerIn(auth.WithCredential(AuthedContext(t), auth.CredentialSession), "q-who")
		}},
		{name: "the command-line login", answer: func(t *testing.T, f *asyncAnswerFixture) error {
			return f.answerIn(software(AuthedContext(t)), "q-who")
		}},
		{name: "an end user", answer: func(t *testing.T, f *asyncAnswerFixture) error {
			_, err := f.repo.ORM().Exec(context.Background(), `INSERT INTO engine_end_users (id, org_id, external_id) VALUES ('eu', 'acme', 'cust-1')`)
			require.NoError(t, err)
			_, err = f.repo.ORM().Exec(context.Background(), `UPDATE chats SET end_user_id = 'eu', org_id = 'acme' WHERE id = $1`, f.chatID)
			require.NoError(t, err)
			_, _, err = f.svc.AnswerAsEndUser(endUserSession(t, "test-user", "eu"), "q-who", fixAnswer)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAsyncAnswerFixture(t)
			f.askNodeContinue(t, "q-who", "k-who")
			var sender string
			var personErr error
			f.messages.onMain = func(ctx context.Context, _ *reliantv1.SendMessageRequest) error {
				sender = auth.MustGetUserID(ctx)
				personErr = auth.RequirePerson(ctx, "answer")
				return nil
			}

			require.NoError(t, tc.answer(t, f))

			require.Len(t, f.messages.mainSends, 1)
			assert.Equal(t, "test-user", sender)
			assert.Equal(t, tc.person, personErr == nil, "%v", personErr)
			assert.True(t, f.messages.continuesRun[0])
		})
	}
}

func (f *asyncAnswerFixture) answerIn(ctx context.Context, id string) error {
	_, err := f.svc.ResolveQuestion(ctx, connect.NewRequest(&reliantv1.ResolveQuestionRequest{
		QuestionId: id, Action: "reply", ResponseData: proto.String(fixAnswer),
	}))
	return err
}

// hookedResolver is the question service with a hook before an answer is
// recorded: it has read its question pending by then.
type hookedResolver struct {
	Resolver
	// beforeRecord runs once.
	beforeRecord func()
}

func (r *hookedResolver) AnswerQuestionOwingDelivery(ctx context.Context, id string, responseData *string, answeredBy string, byPerson bool, lease time.Duration) (bool, error) {
	if hook := r.beforeRecord; hook != nil {
		r.beforeRecord = nil
		hook()
	}
	return r.Resolver.AnswerQuestionOwingDelivery(ctx, id, responseData, answeredBy, byPerson, lease)
}

func (f *asyncAnswerFixture) beforeRecord(hook func()) {
	f.svc.deps.Resolver = &hookedResolver{Resolver: f.svc.deps.Resolver, beforeRecord: hook}
}

// Another attempt holds the answer lock for longer than this one waits: the
// person's answer is accepted and left owed, and sent once, later.
func TestNodeAnswer_ABusyLockLeavesTheAnswerOwed(t *testing.T) {
	wait := questions.AsyncAnswerLockWait
	questions.AsyncAnswerLockWait = 50 * time.Millisecond
	t.Cleanup(func() { questions.AsyncAnswerLockWait = wait })
	f := newAsyncAnswerFixture(t)
	f.askNodeContinue(t, "q-busy", "k-busy")
	release, err := questions.NewFromRepo(f.repo).LockAsyncAnswer(context.Background(), "q-busy")
	require.NoError(t, err)
	t.Cleanup(release)

	require.NoError(t, f.answer(t, "q-busy", fixAnswer), "the answer is stored")
	require.NoError(t, f.answer(t, "q-busy", fixAnswer), "and so is its repeat")
	assert.Equal(t, fixAnswer, *f.status(t, "q-busy").ResponseData)
	assert.True(t, f.owed(t, "q-busy"))
	assert.Empty(t, f.messages.mainSends)

	release()
	f.due(t)
	assert.Equal(t, 1, f.deliverOwed(t))
	f.due(t)
	assert.Zero(t, f.deliverOwed(t))
	assert.Len(t, f.messages.mainSends, 1)
}

// Attempts for one answer are refused and it is reopened; another answer is
// recorded. An attempt that still holds the first answer neither erases the
// second nor clears its debt, whether it gets to reopen, settle or retry.
func TestNodeAnswer_ALateAttemptLeavesTheNextAnswerAlone(t *testing.T) {
	f := newAsyncAnswerFixture(t)
	f.askNodeContinue(t, "q-late", "k-late")
	resolver := f.svc.deps.Resolver
	f.messages.mainErr = svcerr.Unavailable("temporal is away")
	require.NoError(t, f.answer(t, "q-late", fixAnswer))
	first, err := resolver.OwedAnswer(context.Background(), "q-late")
	require.NoError(t, err)
	require.NotNil(t, first)
	f.messages.mainErr = svcerr.FailedPrecondition("the chat cannot take a message")
	require.Error(t, f.answer(t, "q-late", fixAnswer), "the repeat is refused and reopens")
	f.messages.mainErr = svcerr.Unavailable("temporal is away")
	require.NoError(t, f.answer(t, "q-late", approveAnswer))

	reopened, err := resolver.ReopenUndeliveredAnswer(context.Background(), "q-late", first.RecordedAt)
	require.NoError(t, err)
	assert.False(t, reopened)
	require.NoError(t, resolver.SettleAnswerDelivery(context.Background(), "q-late", first.RecordedAt))
	after := "run-of-the-first"
	require.NoError(t, resolver.RecordAnswerDeliveryRun(context.Background(), "q-late", first.RecordedAt, &after))

	assert.Equal(t, approveAnswer, *f.status(t, "q-late").ResponseData)
	second, err := resolver.OwedAnswer(context.Background(), "q-late")
	require.NoError(t, err)
	require.NotNil(t, second, "the second answer is still owed")
	assert.Nil(t, second.AfterRun)
	require.NoError(t, resolver.RetryAnswerDeliveryIn(context.Background(), "q-late", first.RecordedAt, -time.Hour))
	assert.Zero(t, f.deliverOwed(t), "nor is its next attempt brought forward")
}

// An attempt is refused and, having read that nothing was written, pauses
// while a repeat of the answer arrives. The repeat cannot write beside it: the
// question ends answered, the repeat's message saying so, never pending beside
// that message.
func TestNodeAnswer_ARefusedAttemptAndARepeatDoNotCross(t *testing.T) {
	f := newAsyncAnswerFixture(t)
	f.askNodeContinue(t, "q-cross", "k-cross")
	f.messages.mainErr = svcerr.FailedPrecondition("the chat cannot take a message")
	writing, firstDone := make(chan struct{}), make(chan struct{})
	repeat := make(chan error, 1)
	f.messages.onWritten = func() {
		// The next send, the repeat's, is accepted: it writes, and returns
		// only once this attempt has finished.
		f.messages.mu.Lock()
		f.messages.mainErr = nil
		f.messages.written = true
		f.messages.onMain = func(context.Context, *reliantv1.SendMessageRequest) error {
			close(writing)
			testkit.Receive(t, "the refused attempt to finish", (<-chan struct{})(firstDone))
			return nil
		}
		f.messages.mu.Unlock()
		go func() { repeat <- f.answer(t, "q-cross", fixAnswer) }()
		// A repeat the lock holds back writes nothing until this attempt
		// lets it go.
		select {
		case <-writing:
		case <-time.After(time.Second):
		}
	}

	err := f.answer(t, "q-cross", fixAnswer)
	close(firstDone)
	require.Error(t, err, "the first send was refused")
	require.NoError(t, testkit.Receive(t, "the repeat", repeat))

	q := f.status(t, "q-cross")
	assert.Equal(t, db.QuestionStatusResolved, q.Status, "the repeat's answer stands")
	require.NotNil(t, q.ResponseData)
	assert.Equal(t, fixAnswer, *q.ResponseData)
	assert.False(t, f.owed(t, "q-cross"))
	assert.Len(t, f.messages.mainSends, 2)
}

// An owed answer with nothing to say is settled, not claimed for ever.
func TestNodeAnswer_AnEmptyOwedAnswerIsSettled(t *testing.T) {
	f := newAsyncAnswerFixture(t)
	f.askNodeContinue(t, "q-empty", "k-empty")
	recorded, err := f.svc.deps.Resolver.AnswerQuestionOwingDelivery(context.Background(), "q-empty", nil, "", true, 0)
	require.NoError(t, err)
	require.True(t, recorded)
	f.due(t)

	assert.Zero(t, f.deliverOwed(t))
	assert.False(t, f.owed(t, "q-empty"))
	assert.Empty(t, f.messages.mainSends)
}

// The send says who asked, for the run that is started for the answer: as it
// was recorded with the question, or that it was not.
func TestNodeAnswer_TheSendSaysWhoAsked(t *testing.T) {
	f := newAsyncAnswerFixture(t)
	for _, tc := range []struct {
		id string
		// identity and automation are the question's columns, SQL.
		identity, automation string
		want                 threadwake.Asker
	}{
		{id: "q-bot", identity: "'app'", automation: "'nightly'", want: threadwake.Asker{Identified: true, ActingIdentity: "app", Automation: "nightly"}},
		{id: "q-owner", identity: "''", automation: "''", want: threadwake.Asker{Identified: true}},
		{id: "q-before", identity: "NULL", automation: "NULL"},
	} {
		f.askNodeContinue(t, tc.id, "k-"+tc.id)
		_, err := f.repo.ORM().Bun().NewRaw(`UPDATE questions SET acting_identity = `+tc.identity+`, automation = `+tc.automation+` WHERE id = ?`, tc.id).Exec(context.Background())
		require.NoError(t, err)
		f.messages.askers = nil

		require.NoError(t, f.answer(t, tc.id, fixAnswer))

		require.Len(t, f.messages.askers, 1, tc.id)
		got := f.messages.askers[0]
		assert.WithinDuration(t, f.status(t, tc.id).CreatedAt, got.AskedAt, 0, tc.id)
		got.AskedAt = time.Time{}
		assert.Equal(t, tc.want, got, tc.id)
	}
}
