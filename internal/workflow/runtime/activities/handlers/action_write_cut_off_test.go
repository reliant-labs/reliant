// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/writeledger"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// memoryLedger is a ledger in memory. unread is how many of its reads fail.
type memoryLedger struct {
	mu     sync.Mutex
	rows   map[string]*core.IntegrationWrite
	unread int
}

func newMemoryLedger() *memoryLedger {
	return &memoryLedger{rows: map[string]*core.IntegrationWrite{}}
}

func (l *memoryLedger) CreateIntegrationWrite(_ context.Context, w *core.IntegrationWrite) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.rows[w.ID] != nil {
		return core.ErrIntegrationWriteExists
	}
	row := *w
	l.rows[w.ID] = &row
	return nil
}

func (l *memoryLedger) CompleteIntegrationWrite(_ context.Context, id string, res core.IntegrationWriteResult) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rows[id].Status, l.rows[id].Ambiguous, l.rows[id].Error = res.Status, res.Ambiguous, res.Error
	return true, nil
}

func (l *memoryLedger) ListIntegrationWritesByID(_ context.Context, ids []string) ([]*core.IntegrationWrite, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.unread > 0 {
		l.unread--
		return nil, errors.New("invalid connection: not found")
	}
	var out []*core.IntegrationWrite
	for _, id := range ids {
		if l.rows[id] != nil {
			out = append(out, l.rows[id])
		}
	}
	return out, nil
}

// dying is a ledger that loses every settled row, as a worker that dies while
// its request is out does.
type dying struct{ *memoryLedger }

func (dying) CompleteIntegrationWrite(context.Context, string, core.IntegrationWriteResult) (bool, error) {
	return false, nil
}

func over(a *ActionActivity, store writeledger.Store) *ActionActivity {
	return a.WithLedger(writeledger.New(writeledger.Deps{Store: store, Runs: nil, Workflows: nil, PRLinks: nil, Now: time.Now}))
}

// runLostStep runs the step times times side by side, all as the same step id.
// The worker of each first attempt dies: after its call when sent, before it
// otherwise.
func runLostStep(t *testing.T, a *ActionActivity, ledger *memoryLedger, input types.ActivityInput, times int, sent bool) []*reliantv1.ActionOutput {
	t.Helper()
	alive, lost := over(a, ledger), over(a, dying{ledger})
	step := func(ctx context.Context, in types.ActivityInput) (*reliantv1.ActionOutput, error) {
		if activity.GetInfo(ctx).Attempt > 1 {
			return alive.Execute(ctx, in)
		}
		if sent {
			_, _ = lost.Execute(ctx, in)
		}
		return nil, errors.New("the worker died")
	}
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(step, activity.RegisterOptions{Name: "Action"})
	var outs []*reliantv1.ActionOutput
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute,
			RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: types.StepActivityMaxAttempts}})
		var futures []workflow.Future
		for range times {
			futures = append(futures, workflow.ExecuteActivity(ctx, "Action", input))
		}
		for _, f := range futures {
			var out reliantv1.ActionOutput
			if err := f.Get(ctx, &out); err != nil {
				return err
			}
			outs = append(outs, &out)
		}
		return nil
	})
	require.NoError(t, env.GetWorkflowError())
	return outs
}

// A write whose worker died with the request out is not sent again, and the
// graph is told that its outcome is unknown.
func TestActionNodeDoesNotSendAWriteItsLostWorkerMayHaveSent(t *testing.T) {
	t.Parallel()
	a, input, calls := scripted(t, true, ok200())

	out := runLostStep(t, a, newMemoryLedger(), input, 1, true)

	assert.Equal(t, 1, *calls)
	assertOutput(t, &reliantv1.ActionOutput{Uses: "signer/sign@1", IsError: true, ErrorCode: "outcome_unknown", Content: types.WriteCutOffMessage}, out[0])
}

// A worker that died before the request went out costs nothing.
func TestActionNodeSendsAWriteItsLostWorkerNeverSent(t *testing.T) {
	t.Parallel()
	a, input, calls := scripted(t, true, ok200())

	out := runLostStep(t, a, newMemoryLedger(), input, 1, false)

	assert.Equal(t, 1, *calls)
	assert.False(t, out[0].GetIsError())
}

// Two executions of one step at once, as nested parallel loops make them, are
// two writes.
func TestActionNodeSendsOncePerExecution(t *testing.T) {
	t.Parallel()
	a, input, calls := scripted(t, true, ok200())

	outs := runLostStep(t, a, newMemoryLedger(), input, 2, true)

	assert.Equal(t, 2, *calls)
	for _, out := range outs {
		assert.Equal(t, "outcome_unknown", out.GetErrorCode())
	}
}

// A read is made again.
func TestActionNodeRepeatsAReadItsLostWorkerMade(t *testing.T) {
	t.Parallel()
	a, input, calls := scripted(t, false, ok200())

	out := runLostStep(t, a, newMemoryLedger(), input, 1, true)

	assert.Equal(t, 2, *calls)
	assert.False(t, out[0].GetIsError())
}

// A write a rate limit refused is sent again, with a ledger as without.
func TestActionNodeRepeatsAWriteARateLimitRefused(t *testing.T) {
	t.Parallel()
	a, input, calls := scripted(t, true, limited(), limited(), ok200())

	out := runStep(t, over(a, newMemoryLedger()), input, types.StepActivityMaxAttempts)

	assert.Equal(t, 3, *calls)
	assert.False(t, out.GetIsError())
}

// A ledger that cannot be read is asked again, and the write goes out once it
// answers. One that never answers ends in outcome_unknown, never in a pause.
func TestActionNodeWaitsForTheLedgerBeforeItSendsAgain(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		unread, calls int
		code          string
	}{
		"it answers on the third attempt": {unread: 1, calls: 1},
		"it never answers":                {unread: 100, code: "outcome_unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, input, calls := scripted(t, true, ok200())
			ledger := newMemoryLedger()
			ledger.unread = tc.unread

			out := runLostStep(t, a, ledger, input, 1, false)

			assert.Equal(t, tc.calls, *calls)
			assert.Equal(t, tc.code, out[0].GetErrorCode())
		})
	}
}

// What a step ends with after an attempt that ran out of its own time.
func TestWriteCutOffByTheStepsOwnTimeFailsTheStep(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		unattended bool
		errType    string
		message    string
	}{
		"a person is there": {errType: types.WriteCutOffErrType, message: types.WriteCutOffMessage + types.WriteCutOffResume},
		"nobody is there":   {unattended: true, errType: types.WriteCutOffUnattendedErrType, message: types.WriteCutOffMessage},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, err, cut := writeCutOff(t.Context(), "signer/sign@1", tc.unattended, &writeledger.CutOffError{RanOutOfTime: true})
			require.True(t, cut)
			require.Nil(t, out)
			var app *temporal.ApplicationError
			require.ErrorAs(t, err, &app)
			assert.Equal(t, tc.errType, app.Type())
			assert.Equal(t, tc.message, app.Message())
			assert.True(t, app.NonRetryable())
		})
	}
	// The provider confirmed it: a pause would make it twice.
	out, err, cut := writeCutOff(t.Context(), "signer/sign@1", false, &writeledger.CutOffError{RanOutOfTime: true, WentThrough: true})
	require.True(t, cut)
	require.NoError(t, err)
	assert.Equal(t, "outcome_unknown", out.GetErrorCode())
	assert.Contains(t, out.GetContent(), "went through")

	_, _, cut = writeCutOff(t.Context(), "signer/sign@1", false, &httpaction.CredentialError{Code: "needs_reauth"})
	assert.False(t, cut, "any other failure is the action's own")
}

// What a step ends with that was started again after it may have sent: a person
// is asked, and with nobody there the run goes on.
func TestWriteCutOffInAStepStartedAgain(t *testing.T) {
	t.Parallel()
	unknown := &writeledger.CutOffError{Restarted: true}

	out, err, cut := writeCutOff(t.Context(), "signer/sign@1", false, unknown)
	require.True(t, cut)
	require.Nil(t, out)
	var app *temporal.ApplicationError
	require.ErrorAs(t, err, &app)
	assert.Equal(t, types.WriteCutOffErrType, app.Type())
	assert.Equal(t, types.WriteCutOffMessage+types.WriteCutOffResume, app.Message())
	assert.True(t, app.NonRetryable())

	out, err, cut = writeCutOff(t.Context(), "signer/sign@1", true, unknown)
	require.True(t, cut)
	require.NoError(t, err)
	assertOutput(t, &reliantv1.ActionOutput{Uses: "signer/sign@1", IsError: true, ErrorCode: "outcome_unknown", Content: types.WriteCutOffMessage}, out)

	// Also after the step's time ran out as the pause landed: nobody there ends
	// no run over a pause.
	out, err, cut = writeCutOff(t.Context(), "signer/sign@1", true, &writeledger.CutOffError{Restarted: true, RanOutOfTime: true})
	require.True(t, cut)
	require.NoError(t, err)
	assert.Equal(t, "outcome_unknown", out.GetErrorCode())

	out, err, cut = writeCutOff(t.Context(), "signer/sign@1", false, &writeledger.CutOffError{Restarted: true, WentThrough: true})
	require.True(t, cut)
	require.NoError(t, err)
	assert.Contains(t, out.GetContent(), "went through")

	// So long ago that the ledger cannot say whether it sent.
	forgotten := &writeledger.CutOffError{Restarted: true, Forgotten: true}
	_, err, cut = writeCutOff(t.Context(), "signer/sign@1", false, forgotten)
	require.True(t, cut)
	require.ErrorAs(t, err, &app)
	assert.Equal(t, types.WriteForgottenMessage+types.WriteCutOffResume, app.Message())
	out, err, cut = writeCutOff(t.Context(), "signer/sign@1", true, forgotten)
	require.True(t, cut)
	require.NoError(t, err)
	assertOutput(t, &reliantv1.ActionOutput{Uses: "signer/sign@1", IsError: true, ErrorCode: "outcome_unknown", Content: types.WriteForgottenMessage}, out)
}

// A step that is started again is a new activity. An integration's write keeps
// its key then, and one of Reliant's own actions gets a new one: closing a pull
// request again would undo a person who reopened it meanwhile.
func TestOnlyAnIntegrationsWriteKeepsItsKeyWhenTheStepIsStartedAgain(t *testing.T) {
	t.Parallel()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	var writes, priors, own []string
	env.RegisterActivityWithOptions(func(ctx context.Context, rtx types.RuntimeContext) error {
		inv := serverActionInvocation(ctx, rtx)
		key, prior := writeKeys(inv, rtx)
		writes, priors, own = append(writes, key), append(priors, prior), append(own, inv.ExecutionKey)
		return nil
	}, activity.RegisterOptions{Name: "Key"})
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
		for dispatch := int32(1); dispatch <= 2; dispatch++ {
			rtx := types.RuntimeContext{WorkflowID: "run-1", StepID: "send", WriteID: "write-1", WriteDispatch: dispatch}
			if err := workflow.ExecuteActivity(ctx, "Key", rtx).Get(ctx, nil); err != nil {
				return err
			}
		}
		return nil
	})
	require.NoError(t, env.GetWorkflowError())
	require.Len(t, writes, 2)
	assert.Equal(t, writes[0], writes[1])
	assert.NotEqual(t, own[0], own[1])
	assert.Equal(t, own, priors, "what a worker that does not name writes calls each execution")
}

// A rolling deploy: a worker from before the write id ran attempt 1 and died
// with the request out. The attempt that follows here still finds its row.
func TestActionNodeFindsWhatAWorkerWithoutWriteIDsSent(t *testing.T) {
	t.Parallel()
	a, input, calls := scripted(t, true, ok200())
	ledger := newMemoryLedger()
	lost, alive := over(a, dying{ledger}), over(a, ledger)
	old := input
	input.Runtime.WriteID, input.Runtime.WriteDispatch = "write-1", 1
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(func(ctx context.Context, in types.ActivityInput) (*reliantv1.ActionOutput, error) {
		if activity.GetInfo(ctx).Attempt > 1 {
			return alive.Execute(ctx, in)
		}
		_, _ = lost.Execute(ctx, old)
		return nil, errors.New("the worker died")
	}, activity.RegisterOptions{Name: "Action"})
	var out reliantv1.ActionOutput
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute,
			RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: types.StepActivityMaxAttempts}})
		return workflow.ExecuteActivity(ctx, "Action", input).Get(ctx, &out)
	})
	require.NoError(t, env.GetWorkflowError())

	assert.Equal(t, 1, *calls)
	assert.Equal(t, "outcome_unknown", out.GetErrorCode())
}

// A rollback after the new worker sent must retain the old worker's ledger id.
func TestOldWorkerFindsWhatAWorkerWithWriteIDsSent(t *testing.T) {
	t.Parallel()
	a, input, calls := scripted(t, true, ok200())
	ledger := newMemoryLedger()
	lost, alive := over(a, dying{ledger}), over(a, ledger)
	input.Runtime.WriteID, input.Runtime.WriteDispatch = "write-1", 1
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(func(ctx context.Context, in types.ActivityInput) (*reliantv1.ActionOutput, error) {
		if activity.GetInfo(ctx).Attempt > 1 {
			// Previous-release workers ignore the added runtime fields.
			in.Runtime.WriteID, in.Runtime.WriteDispatch = "", 0
			return alive.Execute(ctx, in)
		}
		_, _ = lost.Execute(ctx, in)
		return nil, errors.New("the worker died")
	}, activity.RegisterOptions{Name: "Action"})
	var out reliantv1.ActionOutput
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute,
			RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: types.StepActivityMaxAttempts}})
		return workflow.ExecuteActivity(ctx, "Action", input).Get(ctx, &out)
	})
	require.NoError(t, env.GetWorkflowError())
	assert.Equal(t, 1, *calls)
	assert.Equal(t, "outcome_unknown", out.GetErrorCode())
}

// down is a ledger that cannot be reached.
type down struct{ *memoryLedger }

func (down) CreateIntegrationWrite(context.Context, *core.IntegrationWrite) error {
	return errors.New("the database is unreachable")
}

// Every attempt of a step was lost, and the run went on: the step is started
// again as the same write. It sends unless one of the lost attempts may have.
func TestActionNodeStartedAgainAfterItsRetriesRanOut(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		// lost is what each attempt of the first start did before it was lost.
		lost func(ctx context.Context, a *ActionActivity, ledger *memoryLedger, in types.ActivityInput)
		// refused: the service refuses the first start's requests for a rate
		// limit.
		refused bool
		// calls is how many requests the service has seen in the end.
		calls int
		code  string
	}{
		"nothing went out": {lost: func(context.Context, *ActionActivity, *memoryLedger, types.ActivityInput) {}, calls: 1},
		"the ledger was unreachable": {lost: func(ctx context.Context, a *ActionActivity, ledger *memoryLedger, in types.ActivityInput) {
			_, _ = over(a, down{ledger}).Execute(ctx, in)
		}, calls: 1},
		"the service refused": {lost: func(ctx context.Context, a *ActionActivity, ledger *memoryLedger, in types.ActivityInput) {
			_, _ = over(a, ledger).Execute(ctx, in)
		}, refused: true, calls: int(types.StepActivityMaxAttempts) + 1},
		"it may have gone out": {lost: func(ctx context.Context, a *ActionActivity, ledger *memoryLedger, in types.ActivityInput) {
			_, _ = over(a, dying{ledger}).Execute(ctx, in)
		}, calls: 1, code: "outcome_unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			responses := []scriptedCall{ok200()}
			if tc.refused {
				responses = nil
				for range types.StepActivityMaxAttempts {
					responses = append(responses, limited())
				}
				responses = append(responses, ok200())
			}
			a, input, calls := scripted(t, true, responses...)
			input.Runtime.Unattended = true
			input.Runtime.WriteID, input.Runtime.WriteStartedAt = "write-1", time.Now()
			ledger := newMemoryLedger()
			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(func(ctx context.Context, in types.ActivityInput) (*reliantv1.ActionOutput, error) {
				if in.Runtime.WriteDispatch == 1 {
					tc.lost(ctx, a, ledger, in)
					return nil, errors.New("the worker died")
				}
				return over(a, ledger).Execute(ctx, in)
			}, activity.RegisterOptions{Name: "Action"})
			var out reliantv1.ActionOutput
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute,
					RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: types.StepActivityMaxAttempts}})
				first, second := input, input
				first.Runtime.WriteDispatch, second.Runtime.WriteDispatch = 1, 2
				if err := workflow.ExecuteActivity(ctx, "Action", first).Get(ctx, nil); err == nil {
					return errors.New("the first start was not lost")
				}
				return workflow.ExecuteActivity(ctx, "Action", second).Get(ctx, &out)
			})
			require.NoError(t, env.GetWorkflowError())

			assert.Equal(t, tc.calls, *calls)
			assert.Equal(t, tc.code, out.GetErrorCode())
			assert.Equal(t, tc.code != "", out.GetIsError(), out.GetContent())
		})
	}
}
