// Copyright (c) 2027 Reliant Labs
package runtime

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	tlog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
)

// A saved decision reaches the run that waits for it, once: by its signal, or at
// the latest when the wait reaches its time limit.

const (
	approveThenSendYAML = `
name: agent
entry: [confirm]
nodes:
  - id: confirm
    type: approval
    args: {title: "Send it?", timeout: 2h}
  - id: send
    type: action
    args: {uses: http/request@1, with: {url: "https://api.example.com/orders", method: POST}}
edges:
  - from: confirm
    cases: [{to: send, condition: "nodes.confirm.status == 'approved'"}]
`
	approveThenSendInALoopYAML = `
name: agent
entry: [again]
nodes:
  - id: again
    type: loop
    while: iter.iteration < 2
    inline:
      entry: [confirm]
      nodes:
        - id: confirm
          type: approval
          args: {title: "Send it?", timeout: 2h}
        - id: send
          type: action
          args: {uses: http/request@1, with: {url: "https://api.example.com/orders", method: POST}}
      edges:
        - from: confirm
          cases: [{to: send, condition: "nodes.confirm.status == 'approved'"}]
`
	approveThenSendInParallelYAML = `
name: agent
entry: [fan]
nodes:
  - id: fan
    type: loop
    parallel: true
    items: "{{ ['a', 'b'] }}"
    inline:
      entry: [confirm]
      nodes:
        - id: confirm
          type: approval
          args: {title: "Send it?", timeout: 2h}
        - id: send
          type: action
          args: {uses: http/request@1, with: {url: "https://api.example.com/orders", method: POST}}
      edges:
        - from: confirm
          cases: [{to: send, condition: "nodes.confirm.status == 'approved'"}]
`
)

// approvalRun is a run whose steps each need an approval first. Cards are
// card-1, card-2 and so on.
type approvalRun struct {
	*writeRun
	cards   int
	sentAt  []time.Time
	closed  []string
	resolve map[string]interface{}
}

func newApprovalRun(t *testing.T, source string) *approvalRun {
	t.Helper()
	a := &approvalRun{resolve: map[string]interface{}{"success": true}}
	a.writeRun = newWriteRun(t, source, func(r *writeRun, _ string, _ int) (map[string]interface{}, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		a.sentAt = append(a.sentAt, r.env.Now())
		return answered("sent"), nil
	})
	a.env.RegisterActivityWithOptions(func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.cards++
		return map[string]interface{}{"approval_id": cardID(a.cards), "already_resolved": false}, nil
	}, activity.RegisterOptions{Name: "ApprovalCreate"})
	a.env.RegisterActivityWithOptions(func(_ context.Context, in map[string]interface{}) (map[string]interface{}, error) {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.closed = append(a.closed, in["approval_id"].(string))
		return a.resolve, nil
	}, activity.RegisterOptions{Name: "ApprovalResolve"})
	return a
}

func cardID(n int) string { return "card-" + string(rune('0'+n)) }

func (a *approvalRun) signalAt(after time.Duration, name string, data interface{}) {
	a.env.RegisterDelayedCallback(func() { a.env.SignalWorkflow(name, data) }, after)
}

func (a *approvalRun) approveAt(after time.Duration, card int) {
	a.signalAt(after, "signal.approval."+cardID(card), map[string]interface{}{"status": "approved", "action_taken": ""})
}

var approvalShapes = map[string]struct {
	source string
	// together: both cards are raised at once, else the second after the first
	// step.
	together bool
	cards    int
}{
	"top level":     {approveThenSendYAML, true, 1},
	"loop":          {approveThenSendInALoopYAML, false, 2},
	"parallel loop": {approveThenSendInParallelYAML, true, 2},
}

// A decision sent while the run is paused is taken, and starts nothing until the
// run is resumed: not the step behind the card and, in a loop, not the next card.
func TestADecisionSentToAPausedRunStartsNothingUntilTheResume(t *testing.T) {
	t.Parallel()
	const resumeAt = 6 * time.Hour
	for name, shape := range approvalShapes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := newApprovalRun(t, shape.source)
			start := a.env.Now()
			a.signalAt(time.Minute, "signal.pause", nil)
			for card := 1; card <= shape.cards; card++ {
				if card == 1 || shape.together {
					a.approveAt(2*time.Minute, card)
				} else {
					a.approveAt(resumeAt+time.Hour, card)
				}
			}
			cardsWhilePaused := 0
			a.env.RegisterDelayedCallback(func() {
				a.mu.Lock()
				defer a.mu.Unlock()
				cardsWhilePaused = a.cards
			}, resumeAt-time.Minute)
			a.signalAt(resumeAt, "signal.resume", nil)

			a.run()

			require.Len(t, a.sentAt, shape.cards, "every approved step ran once")
			for _, at := range a.sentAt {
				assert.GreaterOrEqual(t, at.Sub(start), resumeAt, "a step ran while the run was paused")
			}
			want := shape.cards
			if !shape.together {
				want = 1
			}
			assert.Equal(t, want, cardsWhilePaused, "no further card while paused")
			assert.Empty(t, a.closed, "the decision was there before the time limit")
		})
	}
}

// Sent twice, a decision counts once: the second of a card is read by nobody,
// the next card's wait included.
func TestADecisionSentTwiceCountsOnce(t *testing.T) {
	t.Parallel()
	for name, shape := range approvalShapes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := newApprovalRun(t, shape.source)
			a.approveAt(time.Minute, 1)
			a.approveAt(time.Minute, 1)
			a.approveAt(2*time.Minute, 1)

			a.run()

			assert.Len(t, a.sentAt, 1, "only the first card was approved")
			assert.Len(t, a.closed, shape.cards-1, "the other card reached its time limit")
		})
	}
}

// The decision was saved and its signal never came. The run takes the saved one
// whole at its time limit.
func TestAWaitAtItsTimeLimitTakesTheSavedDecision(t *testing.T) {
	t.Parallel()
	wait := func(resolve map[string]interface{}) map[string]interface{} {
		var suite temporaltest.WorkflowTestSuite
		env := suite.NewTestWorkflowEnvironment()
		registerDecisionProbe(env, resolve)
		env.ExecuteWorkflow(decisionProbe(false))
		require.NoError(t, env.GetWorkflowError())
		var out map[string]interface{}
		require.NoError(t, env.GetWorkflowResult(&out))
		return out
	}

	assert.Equal(t, map[string]interface{}{"approval_id": "card-1", "status": "timeout", "action_taken": ""},
		wait(map[string]interface{}{"success": true}), "nobody decided")
	assert.Equal(t, map[string]interface{}{
		"approval_id": "card-1", "status": "approved", "action_taken": "deploy", "connection_id": "conn-1", "change_approval_grant_id": "grant-1",
	}, wait(map[string]interface{}{"success": true, "decision": map[string]interface{}{
		"status": "approved", "action_taken": "deploy", "connection_id": "conn-1", "change_approval_grant_id": "grant-1",
	}}))
	assert.Equal(t, map[string]interface{}{"approval_id": "card-1", "status": "denied", "action_taken": "", "denial_reason": "not today"},
		wait(map[string]interface{}{"success": true, "decision": map[string]interface{}{"status": "denied", "denial_reason": "not today"}}))

	approved := newApprovalRun(t, approveThenSendYAML)
	approved.resolve = map[string]interface{}{"success": true, "decision": map[string]interface{}{"status": "approved"}}
	approved.run()
	assert.Len(t, approved.sentAt, 1, "the step behind the approval runs")
}

const savedAnswer = `{"answers":[{"question":"What visual style?","selected":["Clinical Minimal"]}]}`

// The same for both questions a run waits for.
func TestAQuestionAtItsTimeLimitTakesTheSavedAnswer(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		reply map[string]interface{}
		want  interface{}
	}{
		"answered":   {map[string]interface{}{"success": true, "already_resolved": true, "answer": savedAnswer}, "Clinical Minimal"},
		"unanswered": {map[string]interface{}{"success": true}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
				return map[string]interface{}{"question_id": "q-1"}, nil
			}, activity.RegisterOptions{Name: "QuestionCreate"})
			env.RegisterActivityWithOptions(func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
				return tc.reply, nil
			}, activity.RegisterOptions{Name: "QuestionResolve"})
			env.ExecuteWorkflow(func(ctx workflow.Context) (map[string]interface{}, error) {
				return executeAskQuestionSignalFlow(ctx, askQuestionExecution{StepID: "ask", Logger: workflow.GetLogger(ctx)})
			})
			require.NoError(t, env.GetWorkflowError())
			var out map[string]interface{}
			require.NoError(t, env.GetWorkflowResult(&out))
			assert.Equal(t, tc.want, out["response"])
			assert.Equal(t, tc.want != "", out["has_feedback"])

			tool := newAskUserYieldRun(t)
			tool.resolveReply = tc.reply
			content := tool.run(t)
			if tc.want == "" {
				assert.Equal(t, "The user did not respond in time.", content)
			} else {
				assert.Contains(t, content, tc.want)
			}
		})
	}
}

// Closing the card has no last attempt: the run never goes on as "timeout" while
// it can't tell whether a decision was saved.
func TestAWaitAtItsTimeLimitKeepsAskingForTheSavedDecision(t *testing.T) {
	t.Parallel()
	const failures = 6 // the test environment stops any activity after ten
	failing := func(reply map[string]interface{}) func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
		attempts := 0
		return func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
			if attempts++; attempts <= failures {
				return nil, errors.New("the database is away")
			}
			return reply, nil
		}
	}
	card := func(key string) func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
		return func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
			return map[string]interface{}{key: "card-1"}, nil
		}
	}
	wait := func(create, resolve string, key string, reply map[string]interface{}, flow func(workflow.Context) (map[string]interface{}, error)) map[string]interface{} {
		var suite temporaltest.WorkflowTestSuite
		env := suite.NewTestWorkflowEnvironment()
		env.RegisterActivityWithOptions(card(key), activity.RegisterOptions{Name: create})
		env.RegisterActivityWithOptions(failing(reply), activity.RegisterOptions{Name: resolve})
		env.ExecuteWorkflow(flow)
		require.NoError(t, env.GetWorkflowError())
		var out map[string]interface{}
		require.NoError(t, env.GetWorkflowResult(&out))
		return out
	}

	approval := wait("ApprovalCreate", "ApprovalResolve", "approval_id",
		map[string]interface{}{"success": true, "decision": map[string]interface{}{"status": "approved"}},
		func(ctx workflow.Context) (map[string]interface{}, error) {
			return executeApprovalSignalFlow(ctx, approvalExecution{StepID: "confirm", Logger: workflow.GetLogger(ctx)})
		})
	assert.Equal(t, "approved", approval["status"])

	question := wait("QuestionCreate", "QuestionResolve", "question_id",
		map[string]interface{}{"success": true, "answer": savedAnswer},
		func(ctx workflow.Context) (map[string]interface{}, error) {
			return executeAskQuestionSignalFlow(ctx, askQuestionExecution{StepID: "ask", Logger: workflow.GetLogger(ctx)})
		})
	assert.Equal(t, "Clinical Minimal", question["response"])

	tool, left := newAskUserYieldRun(t), failures
	tool.resolveReply = map[string]interface{}{"success": true, "answer": savedAnswer}
	tool.resolveErr = func() error {
		if left--; left >= 0 {
			return errors.New("the database is away")
		}
		return nil
	}
	assert.Contains(t, tool.run(t), "Clinical Minimal")
}

// A paused run refuses its steps (ActivityWrapper.Execute), closing the card
// among them. A wait whose time limit passes meanwhile closes it at the resume,
// and takes an answer saved until then.
func TestAWaitWhoseTimeLimitPassesInAPauseTakesTheAnswerAtTheResume(t *testing.T) {
	t.Parallel()
	r := newAskUserYieldRun(t)
	paused, refused := false, 0
	r.resolveReply = map[string]interface{}{"success": true, "answer": savedAnswer}
	r.resolveErr = func() error {
		if paused {
			refused++
			return errors.New("workflow is stopped (WORKFLOW_STOP_REASON_PAUSED); not executing QuestionResolve")
		}
		return nil
	}
	const limit = 24 * time.Hour
	r.at(t, limit-time.Minute, func() { paused = true; r.env.SignalWorkflow("signal.pause", nil) })
	r.at(t, limit+time.Minute, func() { paused = false; r.env.SignalWorkflow("signal.resume", nil) })

	assert.Contains(t, r.run(t), "Clinical Minimal")
	assert.Greater(t, refused, 3)
}

// A blocking ask_user keeps its question open through a pause: an answer given
// meanwhile is taken, and the run goes on with it at the resume.
func TestAnAskUserAnsweredWhilePausedGoesOnAtTheResume(t *testing.T) {
	t.Parallel()
	r := newAskUserYieldRun(t)
	start := r.env.Now()
	r.at(t, time.Minute, func() { r.env.SignalWorkflow("signal.pause", nil) })
	r.at(t, 2*time.Minute, r.answer)
	r.at(t, 6*time.Hour, func() { r.env.SignalWorkflow("signal.resume", nil) })

	content := r.run(t)

	assert.Contains(t, content, "Clinical Minimal")
	assert.Empty(t, r.resolved, "the question was neither closed nor asked again")
	assert.GreaterOrEqual(t, r.env.Now().Sub(start), 6*time.Hour)
}

const decisionProbeName = "saved-decision-probe"

// decisionProbe waits for one approval and sets a timer if it was approved.
// legacy waits as the code before the change did, which read nothing of the
// activity's answer.
func decisionProbe(legacy bool) func(workflow.Context) (map[string]interface{}, error) {
	return func(ctx workflow.Context) (map[string]interface{}, error) {
		if legacy {
			activityCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: 30 * time.Second})
			if err := workflow.ExecuteActivity(activityCtx, "ApprovalCreate", map[string]interface{}{}).Get(ctx, nil); err != nil {
				return nil, err
			}
			if err := workflow.Sleep(ctx, time.Second); err != nil {
				return nil, err
			}
			err := workflow.ExecuteActivity(activityCtx, "ApprovalResolve", map[string]interface{}{}).Get(ctx, nil)
			return map[string]interface{}{"status": "timeout"}, err
		}
		out, err := executeApprovalSignalFlow(ctx, approvalExecution{StepID: "confirm", TimeoutStr: "1s", Logger: workflow.GetLogger(ctx)})
		if err != nil || out["status"] != "approved" {
			return out, err
		}
		return out, workflow.Sleep(ctx, time.Millisecond)
	}
}

type activityRegistry interface {
	RegisterActivityWithOptions(a interface{}, options activity.RegisterOptions)
}

func registerDecisionProbe(reg activityRegistry, resolve map[string]interface{}) {
	reg.RegisterActivityWithOptions(func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{"approval_id": "card-1", "already_resolved": false}, nil
	}, activity.RegisterOptions{Name: "ApprovalCreate"})
	reg.RegisterActivityWithOptions(func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
		return resolve, nil
	}, activity.RegisterOptions{Name: "ApprovalResolve"})
}

func replayDecisionProbe(h *historypb.History) error {
	r := worker.NewWorkflowReplayer()
	r.RegisterWorkflowWithOptions(decisionProbe(false), workflow.RegisterOptions{Name: decisionProbeName})
	return r.ReplayWorkflowHistory(tlog.NewStructuredLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), h)
}

// A run recorded before the change goes on as "timeout", also when its activity
// already ran on the new release and answered with a decision. Only a run that
// meets a saved decision records the marker.
func TestSavedDecisionGate(t *testing.T) {
	s := startCANProbeServer(t)
	nobody := map[string]interface{}{"success": true}
	saved := map[string]interface{}{"success": true, "decision": map[string]interface{}{"status": "approved"}}
	for name, tc := range map[string]struct {
		legacy  bool
		resolve map[string]interface{}
		markers int
		status  string
	}{
		"recorded before": {true, nobody, 0, "timeout"},
		"recorded before, answered by a new worker": {true, saved, 0, "timeout"},
		"recorded now":                 {false, saved, 1, "approved"},
		"recorded now, nobody decided": {false, nobody, 0, "timeout"},
	} {
		t.Run(name, func(t *testing.T) {
			queue := "saved-decision-" + name
			w := worker.New(s.client, queue, temporaltest.WorkerOptions(worker.Options{}))
			w.RegisterWorkflowWithOptions(decisionProbe(tc.legacy), workflow.RegisterOptions{Name: decisionProbeName})
			registerDecisionProbe(w, tc.resolve)
			require.NoError(t, w.Start())
			defer w.Stop()
			ctx := context.Background()
			run, err := s.client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
				ID: queue, TaskQueue: queue, WorkflowExecutionTimeout: 2 * time.Minute,
			}, decisionProbeName)
			require.NoError(t, err)
			var out map[string]interface{}
			require.NoError(t, run.Get(ctx, &out))
			assert.Equal(t, tc.status, out["status"])

			h := s.history(run.GetID(), run.GetRunID())
			require.Equal(t, tc.markers, changeMarkers(h, savedDecisionChangeID))
			require.NoError(t, replayDecisionProbe(h))
		})
	}
}
