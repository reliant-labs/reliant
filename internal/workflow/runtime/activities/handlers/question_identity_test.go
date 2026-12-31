// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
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

// A question an earlier run left unanswered is the one the next run waits on,
// when it is the same question; its answer is signalled to the workflow id
// both runs share.
func TestQuestionCreate_AnUnansweredQuestionIsNotAskedTwice(t *testing.T) {
	t.Parallel()
	f := newRunEventFixture(t, false)

	first := askQuestion(t, f, stepQuestion(f, "run-1"))
	assert.Equal(t, first, askQuestion(t, f, stepQuestion(f, "run-2")))

	reworded := stepQuestion(f, "run-3")
	metadata := `{"type":"ask_user","questions":[{"question":"Delete it?"}]}`
	reworded.Metadata = &metadata
	assert.NotEqual(t, first.QuestionID, askQuestion(t, f, reworded).QuestionID, "another question is asked for itself")

	later := stepQuestion(f, "run-3")
	later.LoopIteration = 1
	assert.NotEqual(t, first.QuestionID, askQuestion(t, f, later).QuestionID, "so is the next iteration's")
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

// A worker of the previous release wrote the question and its result was lost:
// the retry waits on that question. Once answered, such a row does not say
// which run it was for, and nobody's answer is assumed.
func TestQuestionCreate_ThePreviousReleasesQuestion(t *testing.T) {
	t.Parallel()
	f := newRunEventFixture(t, false)

	planted := plantPreviousReleaseQuestion(t, f, stepQuestion(f, ""))
	assert.Equal(t, QuestionCreateOutput{QuestionID: planted}, askQuestion(t, f, stepQuestion(f, "run-1")))
	assert.Equal(t, QuestionCreateOutput{QuestionID: planted}, askQuestion(t, f, stepQuestion(f, "")), "asked by workflow code without the run id")
	assert.Equal(t, 1, questionCount(t, f))

	answerQuestion(t, f, planted)
	assert.False(t, askQuestion(t, f, stepQuestion(f, "run-1")).AlreadyResolved)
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
	answerQuestion(t, f, asked.QuestionID) // so the pending lookup does not find it either
	late, err := attemptQuestion(t, f, &questionLookups{QuestionsByStep: rows, blind: 1}, stepQuestion(f, "run-1"))
	require.NoError(t, err)
	assert.Equal(t, QuestionCreateOutput{QuestionID: asked.QuestionID, AlreadyResolved: true, ResponseData: identityAnswer}, late)
	assert.Equal(t, 1, questionCount(t, f))
}

// An unkeyed async question follows the same rule: another run's answer is not
// reported, and one nobody answered yet is not posted twice.
func TestQuestionAsync_AnUnkeyedAnswerCountsForItsOwnRun(t *testing.T) {
	t.Parallel()
	f := newRunEventFixture(t, false)
	a := newQuestionAsyncActivity(f.h)
	// Each ask is activity "0" of its run.
	post := func(runID, onAnswer string) (out QuestionAsyncOutput) {
		env := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
		env.RegisterActivity(a.Execute)
		val, err := env.ExecuteActivity(a.Execute, QuestionAsyncInput{
			ChatID: f.chatID, WorkflowID: f.chatID, TemporalWorkflowID: f.chatID, ThreadID: f.chatID,
			RunID: runID, StepID: "notify", OnAnswer: onAnswer,
		})
		require.NoError(t, err)
		require.NoError(t, val.Get(&out))
		return out
	}
	ask := func(runID string) QuestionAsyncOutput { return post(runID, AsyncQuestionOnAnswerContinue) }

	first := ask("run-1")
	assert.Equal(t, first.QuestionID, ask("run-1").QuestionID)
	assert.Equal(t, first.QuestionID, ask("run-2").QuestionID, "still in the inbox")
	assert.NotEqual(t, first.QuestionID, post("run-3", AsyncQuestionOnAnswerRecord).QuestionID, "its answer goes elsewhere")

	ok, err := questions.NewFromRepo(f.h.Repo()).AnswerQuestion(context.Background(), first.QuestionID, ptrString(identityAnswer), f.userID)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, AsyncQuestionStatusAnswered, ask("run-1").Status, "the run finds its own answer")
	second := ask("run-2")
	assert.Equal(t, AsyncQuestionStatusPending, second.Status, "nobody has answered the second run")
	assert.NotEqual(t, first.QuestionID, second.QuestionID)
}

func ptrString(s string) *string { return &s }
