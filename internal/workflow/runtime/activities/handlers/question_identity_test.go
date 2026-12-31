// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
)

const identityAnswer = `{"answers":[{"question":"Go ahead?","selected":["Yes"],"freetext":""}]}`

func stepQuestion(f *runEventFixture, runID string) QuestionCreateInput {
	metadata := `{"type":"ask_user","questions":[{"question":"Go ahead?"}]}`
	return QuestionCreateInput{
		ChatID: f.chatID, WorkflowID: f.chatID, TemporalWorkflowID: f.chatID, ThreadID: f.chatID,
		RunID: runID, StepID: "ask", Metadata: &metadata,
	}
}

func toolCallQuestion(f *runEventFixture, runID, call string) QuestionCreateInput {
	in := stepQuestion(f, runID)
	metadata := `{"type":"ask_user","tool_call_id":"` + call + `","questions":[{"question":"Go ahead?"}]}`
	in.StepID, in.ToolCallID, in.Metadata = "execute_tools", call, &metadata
	return in
}

// attemptQuestion runs QuestionCreate as activity "0" of in.RunID, reading
// questions through lookup.
func attemptQuestion(t *testing.T, f *runEventFixture, lookup QuestionsByStep, in QuestionCreateInput) (out QuestionCreateOutput, err error) {
	t.Helper()
	env := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
	act := NewQuestionCreateActivity(rowreads.WithRepo(f.h.Repo()), questions.NewFromRepo(f.h.Repo()), lookup, runevents.NewStore(f.h.Repo().ORM()))
	env.RegisterActivity(act.Execute)
	val, err := env.ExecuteActivity(act.Execute, in)
	if err != nil {
		return out, err
	}
	require.NoError(t, val.Get(&out))
	return out, nil
}

func askQuestion(t *testing.T, f *runEventFixture, in QuestionCreateInput) QuestionCreateOutput {
	t.Helper()
	out, err := attemptQuestion(t, f, store.NewQuestionExtStore(f.h.Repo().ORM()), in)
	require.NoError(t, err)
	return out
}

func answerQuestion(t *testing.T, f *runEventFixture, id string) {
	t.Helper()
	answer := identityAnswer
	require.NoError(t, questions.NewFromRepo(f.h.Repo()).ResolveQuestion(context.Background(), id, &answer))
}

func questionCount(t *testing.T, f *runEventFixture) int {
	t.Helper()
	all, err := store.NewQuestionExtStore(f.h.Repo().ORM()).ListQuestionsByChat(context.Background(), f.chatID)
	require.NoError(t, err)
	return len(all)
}

// plantPreviousReleaseQuestion writes the row the previous release's
// QuestionCreate wrote for in: the same columns under a random id.
func plantPreviousReleaseQuestion(t *testing.T, f *runEventFixture, in QuestionCreateInput) string {
	t.Helper()
	id, iteration := uuid.NewString(), in.LoopIteration
	var call *string
	if in.ToolCallID != "" {
		call = &in.ToolCallID
	}
	require.NoError(t, questions.NewFromRepo(f.h.Repo()).CreateQuestion(context.Background(), &db.Question{
		ID: id, ChatID: in.ChatID, WorkflowID: in.WorkflowID, TemporalWorkflowID: in.TemporalWorkflowID, ThreadID: in.ThreadID,
		StepID: in.StepID, LoopIteration: &iteration, Status: db.QuestionStatusPending, Metadata: in.Metadata, ToolCallID: call,
		CreatedAt: time.Now().UTC(),
	}))
	return id
}

// An answer counts for the run it was given to. The same run finds it again,
// on a retry and after a reset (which keeps RunID).
func TestQuestionCreate_AnAnswerCountsForItsOwnRun(t *testing.T) {
	t.Parallel()
	f := newRunEventFixture(t, false)

	first := askQuestion(t, f, stepQuestion(f, "run-1"))
	assert.Equal(t, first, askQuestion(t, f, stepQuestion(f, "run-1")), "a retry asks nothing new")
	answerQuestion(t, f, first.QuestionID)
	assert.Equal(t, QuestionCreateOutput{QuestionID: first.QuestionID, AlreadyResolved: true, ResponseData: identityAnswer},
		askQuestion(t, f, stepQuestion(f, "run-1")), "the run finds its own answer")

	second := askQuestion(t, f, stepQuestion(f, "run-2"))
	assert.False(t, second.AlreadyResolved, "nobody has answered the second run")
	assert.NotEqual(t, first.QuestionID, second.QuestionID)
	assert.Equal(t, 2, questionCount(t, f))
}

func questionRow(t *testing.T, f *runEventFixture, id string) *db.Question {
	t.Helper()
	q, err := store.NewQuestionExtStore(f.h.Repo().ORM()).GetQuestion(context.Background(), id)
	require.NoError(t, err)
	require.NotNil(t, q)
	return q
}

// laterRun is in as asked by runID, a run that starts now: whatever is open
// was asked before it.
func laterRun(in QuestionCreateInput, runID string) QuestionCreateInput {
	in.RunID, in.RunStartedAtMs = runID, time.Now().Add(time.Millisecond).UnixMilli()
	return in
}

func openQuestions(t *testing.T, f *runEventFixture) (ids []string) {
	t.Helper()
	pending, err := store.NewQuestionExtStore(f.h.Repo().ORM()).ListPendingQuestionsByChat(context.Background(), f.chatID)
	require.NoError(t, err)
	for _, q := range pending {
		ids = append(ids, q.ID)
	}
	return ids
}

// questionFeed is what the chat's feed says of question id, oldest first.
func questionFeed(t *testing.T, f *runEventFixture, id string) (statuses []string) {
	t.Helper()
	updates, err := store.ChatUpdatesSince(context.Background(), f.h.Repo().ORM(), f.chatID, 0, 100)
	require.NoError(t, err)
	for _, u := range updates {
		var q core.QuestionUpdate
		if json.Unmarshal(u.Data, &q) == nil && q.QuestionID == id {
			statuses = append(statuses, q.Status)
		}
	}
	return statuses
}

// A question an earlier run left open is closed when the next run asks the
// same one: the person sees one question, and is told of it once. It belongs to
// the run that asks it, so a retry or a reset finds it again after it is
// answered.
func TestQuestionCreate_AnOpenQuestionIsReplacedByTheNextRuns(t *testing.T) {
	t.Parallel()
	f := newRunEventFixture(t, true)

	first := askQuestion(t, f, stepQuestion(f, "run-1"))
	next := laterRun(stepQuestion(f, ""), "run-2")
	second := askQuestion(t, f, next)
	require.NotEqual(t, first.QuestionID, second.QuestionID)
	assert.Equal(t, []string{second.QuestionID}, openQuestions(t, f))
	assert.Nil(t, questionRow(t, f, first.QuestionID).ResponseData, "nobody answered the closed one")
	assert.Equal(t, []string{"pending", "resolved"}, questionFeed(t, f, first.QuestionID))
	assert.Equal(t, []string{"pending"}, questionFeed(t, f, second.QuestionID))
	assert.Len(t, f.events(t), 2, "each run is blocked once")

	assert.Equal(t, second, askQuestion(t, f, next), "a retry")
	assert.Equal(t, []string{second.QuestionID}, openQuestions(t, f), "closes nothing")
	answerQuestion(t, f, second.QuestionID)
	assert.Equal(t, QuestionCreateOutput{QuestionID: second.QuestionID, AlreadyResolved: true, ResponseData: identityAnswer},
		askQuestion(t, f, next), "the run finds its answer")
	assert.Equal(t, 2, questionCount(t, f), "and asks nothing again")
}

// answeringLookup answers the open question after the activity has read it,
// before it can close it.
type answeringLookup struct {
	QuestionsByStep
	answer func(id string)
}

func (l answeringLookup) ListPendingQuestionsByWorkflowStepIteration(ctx context.Context, workflowID, stepID string, iteration int) ([]*db.Question, error) {
	pending, err := l.QuestionsByStep.ListPendingQuestionsByWorkflowStepIteration(ctx, workflowID, stepID, iteration)
	for _, q := range pending {
		l.answer(q.ID)
	}
	return pending, err
}

// The person answers the old question at the moment the next run asks. One of
// the two is first: an answer that is keeps standing, one that is not is
// refused. The next run asks its own either way.
func TestQuestionCreate_AnAnswerRacesTheReplacement(t *testing.T) {
	t.Parallel()
	t.Run("the answer is first", func(t *testing.T) {
		t.Parallel()
		f := newRunEventFixture(t, false)
		first := askQuestion(t, f, stepQuestion(f, "run-1"))
		second, err := attemptQuestion(t, f, answeringLookup{store.NewQuestionExtStore(f.h.Repo().ORM()), func(id string) { answerQuestion(t, f, id) }},
			laterRun(stepQuestion(f, ""), "run-2"))
		require.NoError(t, err)
		assert.False(t, second.AlreadyResolved)
		assert.Equal(t, []string{second.QuestionID}, openQuestions(t, f))
		kept := questionRow(t, f, first.QuestionID).ResponseData
		require.NotNil(t, kept)
		assert.Equal(t, identityAnswer, *kept)
	})
	t.Run("the replacement is first", func(t *testing.T) {
		t.Parallel()
		f := newRunEventFixture(t, false)
		first := askQuestion(t, f, stepQuestion(f, "run-1"))
		askQuestion(t, f, laterRun(stepQuestion(f, ""), "run-2"))
		answer := identityAnswer
		err := questions.NewFromRepo(f.h.Repo()).ResolveQuestion(context.Background(), first.QuestionID, &answer)
		assert.True(t, svcerr.IsFailedPrecondition(err), "err = %v", err)
		assert.ErrorContains(t, err, "already answered or closed")
		assert.Nil(t, questionRow(t, f, first.QuestionID).ResponseData)
	})
}

// A question that a run waits on is never closed: not one of the same run,
// which parallel items ask side by side, and not a later run's when a late
// attempt of the run before it asks.
func TestQuestionCreate_AWaitedOnQuestionStaysOpen(t *testing.T) {
	t.Parallel()
	f := newRunEventFixture(t, false)

	left := laterRun(stepQuestion(f, ""), "run-2")
	left.Position = "left"
	right := left
	right.Position = "right"
	// The run began before either was asked, and its clock may be ahead.
	right.RunStartedAtMs = time.Now().Add(time.Minute).UnixMilli()
	a, b := askQuestion(t, f, left), askQuestion(t, f, right)
	assert.ElementsMatch(t, []string{a.QuestionID, b.QuestionID}, openQuestions(t, f))

	late := stepQuestion(f, "run-1")
	late.RunStartedAtMs = time.Now().Add(-time.Hour).UnixMilli()
	askQuestion(t, f, late)
	assert.Subset(t, openQuestions(t, f), []string{a.QuestionID, b.QuestionID})
}

// Only the same question is replaced: another text, another iteration and an
// ask_user call's stay open.
func TestQuestionCreate_OtherOpenQuestionsStayOpen(t *testing.T) {
	t.Parallel()
	f := newRunEventFixture(t, false)

	first := askQuestion(t, f, stepQuestion(f, "run-1"))
	call := askQuestion(t, f, toolCallQuestion(f, "run-1", "call-1"))
	reworded := laterRun(stepQuestion(f, ""), "run-2")
	metadata := `{"type":"ask_user","questions":[{"question":"Delete it?"}]}`
	reworded.Metadata = &metadata
	askQuestion(t, f, reworded)
	later := laterRun(stepQuestion(f, ""), "run-2")
	later.LoopIteration = 1
	askQuestion(t, f, later)
	askQuestion(t, f, laterRun(toolCallQuestion(f, "", "call-2"), "run-2"))

	for _, id := range []string{first.QuestionID, call.QuestionID} {
		assert.Equal(t, db.QuestionStatusPending, questionRow(t, f, id).Status)
	}
}

// An ask_user call is carried into the run that continues its own, with its
// question and answer.
func TestQuestionCreate_AToolCallKeepsItsQuestionAcrossRuns(t *testing.T) {
	t.Parallel()
	f := newRunEventFixture(t, false)

	asked := askQuestion(t, f, toolCallQuestion(f, "run-1", "call-1"))
	assert.Equal(t, asked, askQuestion(t, f, toolCallQuestion(f, "run-2", "call-1")))
	answerQuestion(t, f, asked.QuestionID)
	assert.Equal(t, QuestionCreateOutput{QuestionID: asked.QuestionID, AlreadyResolved: true, ResponseData: identityAnswer},
		askQuestion(t, f, toolCallQuestion(f, "run-2", "call-1")))
	assert.False(t, askQuestion(t, f, toolCallQuestion(f, "run-2", "call-2")).AlreadyResolved, "another call asks for itself")

	planted := plantPreviousReleaseQuestion(t, f, toolCallQuestion(f, "", "call-3"))
	answerQuestion(t, f, planted)
	assert.Equal(t, QuestionCreateOutput{QuestionID: planted, AlreadyResolved: true, ResponseData: identityAnswer},
		askQuestion(t, f, toolCallQuestion(f, "run-2", "call-3")), "the previous release's row counts too")
}

// The previous release's rows do not name their run. One from before this run
// is replaced. One from since may be waited on by a parallel item, and stays;
// what an attempt of this activity left is told by the attempt
// (TestAskQuestion_AQuestionThePreviousReleaseAsked).
func TestQuestionCreate_ThePreviousReleasesQuestion(t *testing.T) {
	t.Parallel()
	f := newRunEventFixture(t, false)
	running := stepQuestion(f, "run-1")
	running.RunStartedAtMs = time.Now().Add(-time.Hour).UnixMilli()

	planted := plantPreviousReleaseQuestion(t, f, stepQuestion(f, ""))
	askQuestion(t, f, running)
	assert.Contains(t, openQuestions(t, f), planted)

	next := askQuestion(t, f, laterRun(stepQuestion(f, ""), "run-2"))
	assert.Equal(t, []string{next.QuestionID}, openQuestions(t, f))
}

// questionLookups wraps the real reads: the first failures of them fail with
// err, and the first blind GetQuestion calls find nothing, as an attempt's do
// that reads before another's insert has committed.
type questionLookups struct {
	QuestionsByStep
	failures int
	err      error
	blind    int
}

func (l *questionLookups) fail() bool {
	if l.failures > 0 {
		l.failures--
		return true
	}
	return false
}

func (l *questionLookups) GetQuestion(ctx context.Context, id string) (*db.Question, error) {
	if l.fail() {
		return nil, l.err
	}
	if l.blind > 0 {
		l.blind--
		return nil, nil
	}
	return l.QuestionsByStep.GetQuestion(ctx, id)
}

// A failed lookup does not say that there is no question: the attempt fails
// retryably and asks nothing.
func TestQuestionCreate_AFailedLookupAsksNothing(t *testing.T) {
	t.Parallel()
	f := newRunEventFixture(t, false)
	rows := store.NewQuestionExtStore(f.h.Repo().ORM())
	down := &pgconn.PgError{Severity: "FATAL", Code: "57P01", Message: "terminating connection due to administrator command"}

	asked := askQuestion(t, f, stepQuestion(f, "run-1"))
	_, err := attemptQuestion(t, f, &questionLookups{QuestionsByStep: rows, failures: 1, err: down}, stepQuestion(f, "run-1"))
	require.Error(t, err)
	assert.Equal(t, 1, questionCount(t, f), "it did not go on as if there were none")
	assert.Equal(t, asked, askQuestion(t, f, stepQuestion(f, "run-1")), "the next attempt finds it")
}

// Two attempts of one request make one question: the later insert meets the
// primary key and reports the question that is there.
func TestQuestionCreate_AQuestionCommittedAfterTheLookupIsTheOneWaitedOn(t *testing.T) {
	t.Parallel()
	f := newRunEventFixture(t, false)
	rows := store.NewQuestionExtStore(f.h.Repo().ORM())

	asked := askQuestion(t, f, stepQuestion(f, "run-1"))
	answerQuestion(t, f, asked.QuestionID)
	late, err := attemptQuestion(t, f, &questionLookups{QuestionsByStep: rows, blind: 1}, stepQuestion(f, "run-1"))
	require.NoError(t, err)
	assert.Equal(t, QuestionCreateOutput{QuestionID: asked.QuestionID, AlreadyResolved: true, ResponseData: identityAnswer}, late)
	assert.Equal(t, 1, questionCount(t, f))
}
