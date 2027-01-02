// Copyright (c) 2027 Reliant Labs
package question

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// The answer to a question a run waits for is saved with the debt to send it
// (waiting_answer.go).

const styleAnswer = `{"answers":[{"question":"Which style?","selected":["Bold"]}]}`

// runSignals records what runs are sent.
type runSignals struct {
	mu     sync.Mutex
	err    error
	ended  bool
	sent   []map[string]interface{}
	resets int
}

func (s *runSignals) RefuseWhileHeld(context.Context, string) error { return nil }
func (s *runSignals) SaveDecision(ctx context.Context, _ string, save func(context.Context) error) error {
	return save(ctx)
}

func (s *runSignals) SignalWithRecovery(ctx context.Context, _, _ string, data interface{}, _ map[string]interface{}) error {
	s.mu.Lock()
	s.resets++
	s.mu.Unlock()
	_, err := s.record(ctx, data)
	return err
}

func (s *runSignals) SignalOpenRun(ctx context.Context, _, _ string, data interface{}) (bool, error) {
	return s.record(ctx, data)
}

func (s *runSignals) record(ctx context.Context, data interface{}) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := errors.Join(ctx.Err(), s.err); err != nil {
		return false, err
	}
	if s.ended {
		return false, nil
	}
	s.sent = append(s.sent, data.(map[string]interface{}))
	return true, nil
}

func newWaitingAnswerFixture(t *testing.T) (*asyncAnswerFixture, *runSignals) {
	t.Helper()
	f := newAsyncAnswerFixture(t)
	signals := &runSignals{}
	f.svc.deps.Signals = signals
	f.svc.deps.Writer = messagewrite.Over(f.repo)
	require.NoError(t, rowreads.WorkflowsOf(f.repo).CreateWorkflow(context.Background(), &db.Workflow{
		ID: f.chatID, ChatID: f.chatID, WorkflowName: "agent", Thread: f.chatID, Status: db.Active(),
	}))
	_, err := rowreads.Of(f.repo).CreateThread(context.Background(), &db.Thread{ID: f.chatID, ChatID: f.chatID, CreatedAt: time.Now().UTC()})
	require.NoError(t, err)
	return f, signals
}

// askWaiting asks a blocking ask_user question.
func (f *asyncAnswerFixture) askWaiting(t *testing.T, id string) {
	t.Helper()
	metadata := `{"type":"ask_user","tool_call_id":"call-` + id + `","questions":[{"question":"Which style?"}]}`
	require.NoError(t, questions.NewFromRepo(f.repo).CreateQuestion(context.Background(), &db.Question{
		ID: id, ChatID: f.chatID, WorkflowID: f.chatID, TemporalWorkflowID: f.chatID, ThreadID: f.chatID, StepID: "agent_loop",
		Status: db.QuestionStatusPending, Metadata: &metadata, CreatedAt: time.Now().UTC(),
	}))
}

// replies are the messages the answers left in the chat.
func (f *asyncAnswerFixture) replies(t *testing.T) int {
	t.Helper()
	var n int
	require.NoError(t, f.repo.ORM().Bun().NewRaw(`SELECT count(*) FROM messages WHERE chat_id = ?`, f.chatID).Scan(context.Background(), &n))
	return n
}

func TestWaitingAnswer_IsSentByTheRequest(t *testing.T) {
	f, signals := newWaitingAnswerFixture(t)
	f.askWaiting(t, "q-sent")

	require.NoError(t, f.answer(t, "q-sent", styleAnswer))

	require.Len(t, signals.sent, 1)
	assert.Equal(t, styleAnswer, signals.sent[0]["response_data"])
	assert.False(t, f.owed(t, "q-sent"))
	assert.Equal(t, 1, f.replies(t))
	require.Error(t, f.answer(t, "q-sent", styleAnswer), "answered already")
	assert.Len(t, signals.sent, 1)
}

// The signal does not arrive. The next pass sends the answer, whose message is
// there from the moment the answer is.
func TestWaitingAnswer_IsSentLater(t *testing.T) {
	f, signals := newWaitingAnswerFixture(t)
	f.askWaiting(t, "q-late")
	signals.err = errors.New("temporal is away")
	require.NoError(t, f.answer(t, "q-late", styleAnswer), "the answer is accepted")
	signals.err = nil
	require.True(t, f.owed(t, "q-late"))
	require.Equal(t, 1, f.replies(t), "the run may take the answer from now on")
	resets := signals.resets

	assert.Zero(t, f.deliverOwed(t), "the request still has time")
	f.due(t)
	assert.Equal(t, 1, f.deliverOwed(t))
	f.due(t)
	assert.Zero(t, f.deliverOwed(t), "settled")

	require.Len(t, signals.sent, 1)
	assert.Equal(t, styleAnswer, signals.sent[0]["response_data"])
	assert.Equal(t, resets, signals.resets, "a pass resets no run")
	assert.Equal(t, 1, f.replies(t))
}

// failingWriter cannot save a message.
type failingWriter struct{ MessageWriter }

func (failingWriter) SaveMessageToThreadOnce(context.Context, string, string, int32, string, *string, []string, *int32, string) (*db.Message, bool, error) {
	return nil, false, errors.New("the database is away")
}

// The run's next turn reads the answer's message, so no answer is saved without
// it: the question stays open, and can be answered again.
func TestWaitingAnswer_IsNotSavedWithoutItsMessage(t *testing.T) {
	f, signals := newWaitingAnswerFixture(t)
	f.askWaiting(t, "q-nomsg")
	writer := f.svc.deps.Writer
	f.svc.deps.Writer = failingWriter{writer}

	require.Error(t, f.answer(t, "q-nomsg", styleAnswer))

	q, err := f.svc.deps.Repo.GetQuestionByID(context.Background(), "q-nomsg")
	require.NoError(t, err)
	assert.Equal(t, db.QuestionStatusPending, q.Status)
	assert.Nil(t, q.ResponseData)
	assert.False(t, f.owed(t, "q-nomsg"))
	assert.Empty(t, signals.sent)

	f.svc.deps.Writer = writer
	require.NoError(t, f.answer(t, "q-nomsg", styleAnswer))
	assert.Len(t, signals.sent, 1)
	assert.Equal(t, 1, f.replies(t))
}

// A question whose thread cannot take a message is answered without one.
func TestWaitingAnswer_OfAQuestionWithoutAThread(t *testing.T) {
	for name, threadID := range map[string]string{"asked outside a thread": "", "its thread is gone": "gone"} {
		t.Run(name, func(t *testing.T) {
			f, signals := newWaitingAnswerFixture(t)
			metadata := `{"type":"ask_user","questions":[{"question":"Which style?"}]}`
			require.NoError(t, questions.NewFromRepo(f.repo).CreateQuestion(context.Background(), &db.Question{
				ID: "q-nothread", ChatID: f.chatID, WorkflowID: f.chatID, TemporalWorkflowID: f.chatID, ThreadID: threadID, StepID: "ask",
				Status: db.QuestionStatusPending, Metadata: &metadata, CreatedAt: time.Now().UTC(),
			}))

			require.NoError(t, f.answer(t, "q-nothread", styleAnswer))
			require.Len(t, signals.sent, 1)
			assert.Equal(t, styleAnswer, signals.sent[0]["response_data"])
			assert.Zero(t, f.replies(t))
		})
	}
}

// noThreadReads cannot tell whether a thread is there.
type noThreadReads struct{ Repository }

func (noThreadReads) GetThread(context.Context, string) (*db.Thread, error) {
	return nil, errors.New("the database is away")
}

// Not knowing whether the thread takes a message is no reason to leave it out.
func TestWaitingAnswer_IsNotSavedWhenItsThreadCannotBeRead(t *testing.T) {
	f, signals := newWaitingAnswerFixture(t)
	f.askWaiting(t, "q-unread")
	f.svc.deps.Repo = noThreadReads{f.svc.deps.Repo}

	require.Error(t, f.answer(t, "q-unread", styleAnswer))
	assert.Equal(t, db.QuestionStatusPending, f.status(t, "q-unread").Status)
	assert.Empty(t, signals.sent)
}

// An answer saved without its message, as an older server could leave it, is sent
// only once the message is there: the run's next turn reads it.
func TestWaitingAnswer_OwedWithoutItsMessageGetsItFirst(t *testing.T) {
	f, signals := newWaitingAnswerFixture(t)
	f.askWaiting(t, "q-bare")
	saved, err := f.svc.deps.Resolver.AnswerQuestionOwingDelivery(context.Background(), "q-bare", proto.String(styleAnswer), "", false, waitingAnswerLease)
	require.NoError(t, err)
	require.True(t, saved)
	exec := func(query string) {
		_, err := f.repo.ORM().Exec(context.Background(), query)
		require.NoError(t, err)
	}

	exec(`ALTER TABLE messages ADD CONSTRAINT no_messages CHECK (false) NOT VALID`)
	f.due(t)
	assert.Zero(t, f.deliverOwed(t))
	assert.Empty(t, signals.sent, "not before its message")
	assert.True(t, f.owed(t, "q-bare"))

	exec(`ALTER TABLE messages DROP CONSTRAINT no_messages`)
	f.due(t)
	assert.Equal(t, 1, f.deliverOwed(t))
	require.Len(t, signals.sent, 1)
	assert.Equal(t, styleAnswer, signals.sent[0]["response_data"])
	assert.Equal(t, 1, f.replies(t))
	assert.False(t, f.owed(t, "q-bare"))
}

// Of answers given at once, or sent again after a reply was lost, one is saved,
// with one message.
func TestWaitingAnswer_GivenTwiceIsSavedOnce(t *testing.T) {
	f, signals := newWaitingAnswerFixture(t)
	f.askWaiting(t, "q-twice")
	signals.err = errors.New("temporal is away")

	errs := make(chan error, 4)
	for range cap(errs) {
		go func() { errs <- f.answer(t, "q-twice", styleAnswer) }()
	}
	accepted := 0
	for range cap(errs) {
		if <-errs == nil {
			accepted++
		}
	}
	assert.Equal(t, 1, accepted)
	require.Error(t, f.answer(t, "q-twice", styleAnswer), "answered already")
	assert.Equal(t, 1, f.replies(t))
}

// A run that ended keeps its answer owed for a day, for its owner may continue
// it.
func TestWaitingAnswer_OfAnEndedRun(t *testing.T) {
	f, signals := newWaitingAnswerFixture(t)
	f.askWaiting(t, "q-ended")
	signals.err = errors.New("the run ended")
	require.NoError(t, f.answer(t, "q-ended", styleAnswer))
	signals.err, signals.ended = nil, true

	f.due(t)
	assert.Zero(t, f.deliverOwed(t))
	assert.True(t, f.owed(t, "q-ended"))

	_, err := f.repo.ORM().Exec(context.Background(), `UPDATE questions SET resolved_at = now() - interval '25 hours'`)
	require.NoError(t, err)
	f.due(t)
	assert.Zero(t, f.deliverOwed(t))
	assert.False(t, f.owed(t, "q-ended"))
	assert.Empty(t, signals.sent)
}

// Of a chat on hold, only an answer saved before the hold began is sent.
func TestWaitingAnswer_InAHeldChat(t *testing.T) {
	for name, tc := range map[string]struct {
		heldAt string
		sent   int
	}{
		"saved before the hold": {"now() + interval '1 second'", 1},
		"saved after it began":  {"now() - interval '1 minute'", 0},
	} {
		t.Run(name, func(t *testing.T) {
			f, signals := newWaitingAnswerFixture(t)
			f.askWaiting(t, "q-held")
			signals.err = errors.New("on hold")
			require.NoError(t, f.answer(t, "q-held", styleAnswer))
			signals.err = nil
			_, err := f.repo.ORM().Exec(context.Background(),
				`INSERT INTO chat_holds (chat_id, reason, created_at) VALUES ($1, 'project_deleted', `+tc.heldAt+`)`, f.chatID)
			require.NoError(t, err)

			f.due(t)
			assert.Equal(t, tc.sent, f.deliverOwed(t))
			assert.Len(t, signals.sent, tc.sent)
		})
	}
}

// An answer saved without the debt, as every one was before it, is never sent.
func TestWaitingAnswer_OneSavedWithoutTheDebtIsNotSent(t *testing.T) {
	f, signals := newWaitingAnswerFixture(t)
	f.askWaiting(t, "q-old")
	require.NoError(t, store.ResolveQuestion(context.Background(), f.repo.ORM(), "q-old", proto.String(styleAnswer), time.Now().Add(-time.Hour)))

	f.due(t)
	assert.Zero(t, f.deliverOwed(t))
	assert.Empty(t, signals.sent)
}
