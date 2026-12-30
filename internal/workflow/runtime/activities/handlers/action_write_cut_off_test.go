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
