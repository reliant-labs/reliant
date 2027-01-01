// Copyright (c) 2027 Reliant Labs
package question

import (
	"context"
	"errors"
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
	err    error
	ended  bool
	sent   []map[string]interface{}
	resets int
}

func (s *runSignals) RefuseWhileHeld(context.Context, string) error { return nil }

func (s *runSignals) SignalWithRecovery(ctx context.Context, _, _ string, data interface{}, _ map[string]interface{}) error {
	s.resets++
	_, err := s.record(ctx, data)
	return err
}

func (s *runSignals) SignalOpenRun(ctx context.Context, _, _ string, data interface{}) (bool, error) {
	return s.record(ctx, data)
}

func (s *runSignals) record(ctx context.Context, data interface{}) (bool, error) {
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

// The signal fails, or the process died before it. The next pass sends the
// answer; the message it goes with is there once.
func TestWaitingAnswer_IsSentLater(t *testing.T) {
	for name, save := range map[string]func(*testing.T, *asyncAnswerFixture, *runSignals){
		"the signal failed": func(t *testing.T, f *asyncAnswerFixture, signals *runSignals) {
			signals.err = errors.New("temporal is away")
			require.NoError(t, f.answer(t, "q-late", styleAnswer), "the answer is accepted")
			signals.err = nil
		},
		"the process died": func(t *testing.T, f *asyncAnswerFixture, _ *runSignals) {
			saved, err := f.svc.deps.Resolver.AnswerQuestionOwingDelivery(context.Background(), "q-late", proto.String(styleAnswer), "", false, waitingAnswerLease)
			require.NoError(t, err)
			require.True(t, saved)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, signals := newWaitingAnswerFixture(t)
			f.askWaiting(t, "q-late")
			save(t, f, signals)
			require.True(t, f.owed(t, "q-late"))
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
		})
	}
}

// A reply message that cannot be saved holds the answer back once, not for good.
func TestWaitingAnswer_IsSentWithoutAMessageThatCannotBeSaved(t *testing.T) {
	f, signals := newWaitingAnswerFixture(t)
	f.svc.deps.Writer = &MockMessageWriter{}
	f.askWaiting(t, "q-nomsg")

	require.NoError(t, f.answer(t, "q-nomsg", styleAnswer))
	assert.Empty(t, signals.sent, "the message is tried once more first")
	f.due(t)
	assert.Equal(t, 1, f.deliverOwed(t))
	assert.Len(t, signals.sent, 1)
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
