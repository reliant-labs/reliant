// Copyright (c) 2026 Reliant Labs
package activities

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/temporal"

	wf "github.com/reliant-labs/reliant/internal/workflow"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// A pause or an interrupt cancels a step, and the step is dispatched again as a
// new activity. A write the cancelled dispatch may have sent is not sent again.

// The graphs a write step runs in: each executor dispatches its own steps.
const (
	writeAtTopLevel = "top level"
	writeInALoop    = "loop body"
	writeInASubflow = "sub-workflow"
)

// writeSource is a workflow that makes one method request to url and then says
// what the step ended with: "sent", or its error code and content. method may
// carry further params of the step.
func writeSource(shape, url, method string) string {
	body := `
entry: [send]
nodes:
  - id: send
    type: action
    args:
      uses: http/request@1
      with: {url: "` + url + `/orders", method: ` + method + `}
  - id: report
    type: save_message
    args:
      role: assistant
      content: "{{ has(nodes.send.error_code) && nodes.send.error_code != '' ? nodes.send.error_code + ' ' + nodes.send.content : 'sent' }}"
edges:
  - {from: send, default: report}
`
	inline := strings.ReplaceAll(strings.TrimRight(body, "\n"), "\n", "\n      ")
	switch shape {
	case writeInALoop:
		return "name: agent\nentry: [again]\nnodes:\n  - id: again\n    type: loop\n    while: iter.iteration < 1\n    inline:" + inline + "\n"
	case writeInASubflow:
		return "name: agent\nentry: [sub]\nnodes:\n  - id: sub\n    type: workflow\n    inline:" + inline + "\n"
	default:
		return "name: agent" + body
	}
}

// pauseStep pauses the run and waits until its running write step is cancelled.
func (r *msgRig) pauseStep() {
	r.t.Helper()
	r.signal(wf.SignalPause)
	testkit.Eventually(r.t, "the step's cancel", func() bool {
		d, err := r.client.DescribeWorkflowExecution(context.Background(), r.chat, "")
		require.NoError(r.t, err)
		for _, a := range d.GetPendingActivities() {
			if a.GetActivityType().GetName() == "Action" && a.GetState() != enumspb.PENDING_ACTIVITY_STATE_CANCEL_REQUESTED {
				return false
			}
		}
		return true
	}, testkit.Within(40*time.Second))
}

// startUnattended starts the run with nobody behind it.
func (r *msgRig) startUnattended() client.WorkflowRun {
	r.t.Helper()
	input := grantsWorkflowInput(r.chat, nil)
	input.Inputs[v2.InputKeyUnattended] = true
	run, err := r.client.ExecuteWorkflow(context.Background(), client.StartWorkflowOptions{ID: r.chat, TaskQueue: "message-keys"}, "DynamicWorkflow", input)
	require.NoError(r.t, err)
	return run
}

// sent waits until n requests have reached srv.
func sent(t *testing.T, srv *slowReceiver, n int32) {
	t.Helper()
	testkit.Eventually(t, "the request", func() bool { return srv.got.Load() >= n }, testkit.Within(40*time.Second))
}

// holdAction holds the nth Action activity of a run until release closes, so
// that a pause lands there: after it has run, or in place of running it, as a
// dispatch cancelled before it looked at the ledger.
type holdAction struct {
	interceptor.WorkerInterceptorBase
	nth           int32
	after         bool
	seen          atomic.Int32
	held, release chan struct{}
}

func newHoldAction(nth int32, after bool) *holdAction {
	return &holdAction{nth: nth, after: after, held: make(chan struct{}), release: make(chan struct{})}
}

type holdActionActivity struct {
	interceptor.ActivityInboundInterceptorBase
	root *holdAction
}

func (h *holdAction) InterceptActivity(_ context.Context, next interceptor.ActivityInboundInterceptor) interceptor.ActivityInboundInterceptor {
	a := &holdActionActivity{root: h}
	a.Next = next
	return a
}

func (a *holdActionActivity) ExecuteActivity(ctx context.Context, in *interceptor.ExecuteActivityInput) (interface{}, error) {
	if activity.GetInfo(ctx).ActivityType.Name != "Action" || a.root.seen.Add(1) != a.root.nth {
		return a.Next.ExecuteActivity(ctx, in)
	}
	var out interface{}
	err := errors.New("held until after its cancel")
	if a.root.after {
		out, err = a.Next.ExecuteActivity(ctx, in)
	}
	close(a.root.held)
	select {
	case <-a.root.release:
	case <-ctx.Done():
	}
	return out, err
}

// A write paused with its request out is not sent again on Resume: the run asks
// first, and continuing it sends.
func TestAPausedWriteIsSentOnceUntilSomeoneContinues(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	for _, shape := range []string{writeAtTopLevel, writeInALoop, writeInASubflow} {
		t.Run(shape, func(t *testing.T) {
			srv := newSlowReceiver(t)
			r := actionRig(t, writeSource(shape, srv.URL, "POST"))
			run := r.start()
			sent(t, srv, 1)
			r.pauseStep()
			r.signal(wf.SignalResume)

			r.waitError(types.WriteCutOffMessage + types.WriteCutOffResume)

			require.EqualValues(t, 1, srv.got.Load())
			srv.hold.Store(false)
			r.signal(wf.SignalResume)
			r.complete(run)
			require.EqualValues(t, 2, srv.got.Load())
			r.has("assistant sent")
		})
	}
}

// With nobody there the step answers that the outcome is unknown, and the run
// goes on.
func TestAPausedWriteOfAnUnattendedRunIsNotSentAgain(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	srv := newSlowReceiver(t)
	r := actionRig(t, writeSource(writeAtTopLevel, srv.URL, "POST"))
	run := r.startUnattended()
	sent(t, srv, 1)
	r.pauseStep()
	srv.hold.Store(false)
	r.signal(wf.SignalResume)

	r.complete(run)

	require.EqualValues(t, 1, srv.got.Load())
	r.has("assistant outcome_unknown " + types.WriteCutOffMessage)
}

// The service answered and the pause landed before the result was kept: the
// step says it went through.
func TestAPauseAfterTheAnswerDoesNotSendAgain(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	srv := newSlowReceiver(t)
	srv.hold.Store(false)
	hold := newHoldAction(1, true)
	r := actionRig(t, writeSource(writeAtTopLevel, srv.URL, "POST"), hold)
	run := r.start()
	testkit.Receive(t, "the answered step", hold.held, testkit.Within(40*time.Second))
	r.pauseStep()
	close(hold.release)
	r.signal(wf.SignalResume)

	r.complete(run)

	require.EqualValues(t, 1, srv.got.Load())
	r.has("assistant outcome_unknown The request went through, but the step was cut off before its answer was saved, so its data is missing. It was not sent again.")
}

// The dispatch that follows the first pause is paused before it has looked. The
// one after still finds what the first sent.
func TestAWritePausedTwiceIsSentOnce(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	srv := newSlowReceiver(t)
	hold := newHoldAction(2, false)
	r := actionRig(t, writeSource(writeAtTopLevel, srv.URL, "POST"), hold)
	r.start()
	sent(t, srv, 1)
	r.pauseStep()
	r.signal(wf.SignalResume)
	testkit.Receive(t, "the second dispatch", hold.held, testkit.Within(40*time.Second))
	r.pauseStep()
	close(hold.release)
	r.signal(wf.SignalResume)

	r.waitError(types.WriteCutOffMessage + types.WriteCutOffResume)

	require.EqualValues(t, 1, srv.got.Load())
}

// "Interrupt and send now" cancels the step as a pause does.
func TestAnInterruptedWriteIsSentOnce(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	srv := newSlowReceiver(t)
	r := actionRig(t, writeSource(writeAtTopLevel, srv.URL, "POST"))
	r.start()
	sent(t, srv, 1)
	r.interrupt("use the other account")

	r.waitError(types.WriteCutOffMessage + types.WriteCutOffResume)

	require.EqualValues(t, 1, srv.got.Load())
}

// failedHeartbeats ends the first Action dispatch of a run as failed heartbeats
// do: its request is out when the activity is cancelled, and every retry of it
// is cancelled before it runs.
type failedHeartbeats struct {
	interceptor.WorkerInterceptorBase
	srv  *slowReceiver
	seen atomic.Int32
}

type failedHeartbeatsActivity struct {
	interceptor.ActivityInboundInterceptorBase
	root *failedHeartbeats
}

func (f *failedHeartbeats) InterceptActivity(_ context.Context, next interceptor.ActivityInboundInterceptor) interceptor.ActivityInboundInterceptor {
	a := &failedHeartbeatsActivity{root: f}
	a.Next = next
	return a
}

func (a *failedHeartbeatsActivity) ExecuteActivity(ctx context.Context, in *interceptor.ExecuteActivityInput) (interface{}, error) {
	if activity.GetInfo(ctx).ActivityType.Name != "Action" {
		return a.Next.ExecuteActivity(ctx, in)
	}
	switch n := a.root.seen.Add(1); {
	case n > types.StepActivityMaxAttempts:
		return a.Next.ExecuteActivity(ctx, in)
	case n == 1:
		cut, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = a.Next.ExecuteActivity(cut, in)
		}()
		<-a.root.srv.keys
		cancel()
		<-done
	}
	return nil, temporal.NewApplicationErrorWithOptions("heartbeat RPC failed while running Action; retrying", "HeartbeatCancel",
		temporal.ApplicationErrorOptions{NextRetryDelay: time.Millisecond})
}

// Failed heartbeats start a step again without anyone pausing the run. What it
// may have sent is not sent again either: a person is asked, and with nobody
// there the run goes on.
func TestAWriteWhoseHeartbeatsFailedIsSentOnce(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	t.Run("attended", func(t *testing.T) {
		srv := newSlowReceiver(t)
		r := actionRig(t, writeSource(writeAtTopLevel, srv.URL, "POST"), &failedHeartbeats{srv: srv})
		r.start()

		r.waitError(types.WriteCutOffMessage + types.WriteCutOffResume)

		require.EqualValues(t, 1, srv.got.Load())
	})
	t.Run("unattended", func(t *testing.T) {
		srv := newSlowReceiver(t)
		r := actionRig(t, writeSource(writeAtTopLevel, srv.URL, "POST"), &failedHeartbeats{srv: srv})

		r.complete(r.startUnattended())

		require.EqualValues(t, 1, srv.got.Load())
		r.has("assistant outcome_unknown " + types.WriteCutOffMessage)
	})
}

// lostStart ends the first Action dispatch of a run as retries that all failed
// do, once first has run.
type lostStart struct {
	interceptor.WorkerInterceptorBase
	first func(ctx context.Context, call func(context.Context))
	seen  atomic.Int32
}

type lostStartActivity struct {
	interceptor.ActivityInboundInterceptorBase
	root *lostStart
}

func (l *lostStart) InterceptActivity(_ context.Context, next interceptor.ActivityInboundInterceptor) interceptor.ActivityInboundInterceptor {
	a := &lostStartActivity{root: l}
	a.Next = next
	return a
}

const workersLost = "every worker was lost while running Action"

func (a *lostStartActivity) ExecuteActivity(ctx context.Context, in *interceptor.ExecuteActivityInput) (interface{}, error) {
	if activity.GetInfo(ctx).ActivityType.Name != "Action" || a.root.seen.Add(1) > 1 {
		return a.Next.ExecuteActivity(ctx, in)
	}
	a.root.first(ctx, func(ctx context.Context) { _, _ = a.Next.ExecuteActivity(ctx, in) })
	return nil, temporal.NewNonRetryableApplicationError(workersLost, "WorkerShutdown", nil)
}

// The run pauses when a step's retries have all failed, and Resume starts the
// step again. It sends unless a request may already be out: the person who
// resumed was not told that one may be.
func TestAWriteWhoseRetriesRanOutIsSentUnlessItMayBeOut(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	t.Run("nothing went out", func(t *testing.T) {
		srv := newSlowReceiver(t)
		srv.hold.Store(false)
		r := actionRig(t, writeSource(writeAtTopLevel, srv.URL, "POST"), &lostStart{first: func(context.Context, func(context.Context)) {}})
		run := r.start()
		r.waitError(workersLost)
		r.signal(wf.SignalResume)

		r.complete(run)

		require.EqualValues(t, 1, srv.got.Load())
		r.has("assistant sent")
	})
	t.Run("the service refused it", func(t *testing.T) {
		srv := newSlowReceiver(t)
		srv.hold.Store(false)
		srv.limit.Store(true)
		r := actionRig(t, writeSource(writeAtTopLevel, srv.URL, "POST"), &lostStart{first: func(ctx context.Context, call func(context.Context)) { call(ctx) }})
		run := r.start()
		r.waitError(workersLost)
		r.signal(wf.SignalResume)

		r.complete(run)

		require.EqualValues(t, 2, srv.got.Load())
		r.has("assistant sent")
	})
	t.Run("it may be out", func(t *testing.T) {
		srv := newSlowReceiver(t)
		r := actionRig(t, writeSource(writeAtTopLevel, srv.URL, "POST"), &lostStart{first: func(ctx context.Context, call func(context.Context)) {
			cut, cancel := context.WithCancel(ctx)
			go func() { <-srv.keys; cancel() }()
			call(cut)
		}})
		r.start()
		r.waitError(workersLost)
		r.signal(wf.SignalResume)

		r.waitError(types.WriteCutOffMessage + types.WriteCutOffResume)

		require.EqualValues(t, 1, srv.got.Load())
	})
}

// A key worked out from the time is another one after the pause, so the service
// would take a second request for a new one.
func TestAPausedWriteWithAChangedIdempotencyKeyIsNotSentAgain(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	srv := newSlowReceiver(t)
	r := actionRig(t, writeSource(writeAtTopLevel, srv.URL, `POST, headers: {Idempotency-Key: "order-{{ now() }}"}`))
	r.start()
	sent(t, srv, 1)
	first := strings.TrimPrefix(<-srv.keys, "order-")
	r.pauseStep()
	testkit.Eventually(t, "now() to read another time", func() bool { return time.Now().UTC().Format(time.RFC3339) != first })
	r.signal(wf.SignalResume)

	r.waitError(types.WriteCutOffMessage + types.WriteCutOffResume)

	require.EqualValues(t, 1, srv.got.Load())
}

// Sending these again leaves what sending them once does, so Resume does.
func TestAPausedRequestThatIsSafeToRepeatIsMadeAgain(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	for name, method := range map[string]string{
		"a PUT":                         "PUT",
		"a GET":                         "GET",
		"a POST under an unchanged key": `POST, headers: {Idempotency-Key: order-42}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := newSlowReceiver(t)
			r := actionRig(t, writeSource(writeAtTopLevel, srv.URL, method))
			run := r.start()
			sent(t, srv, 1)
			r.pauseStep()
			srv.hold.Store(false)
			r.signal(wf.SignalResume)

			r.complete(run)

			require.EqualValues(t, 2, srv.got.Load())
			r.has("assistant sent")
		})
	}
}

// A rate limit refused the request, so nothing was written and Resume sends it.
func TestAPausedRateLimitedWriteIsSent(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	srv := newSlowReceiver(t)
	srv.hold.Store(false)
	srv.limit.Store(true)
	r := actionRig(t, writeSource(writeAtTopLevel, srv.URL, "POST"))
	run := r.start()
	testkit.Eventually(t, "the refusal in the ledger", func() bool {
		var n int
		require.NoError(t, r.repo.ORM().QueryRow(context.Background(), `SELECT count(*) FROM integration_writes WHERE status = 'failed' AND NOT ambiguous AND correlation ->> 'execution_key' IS NULL`).Scan(&n))
		return n == 1
	}, testkit.Within(40*time.Second))
	r.pauseStep()
	r.signal(wf.SignalResume)

	r.complete(run)

	require.EqualValues(t, 2, srv.got.Load())
	r.has("assistant sent")
}

// Each iteration of a loop is a write of its own.
func TestALoopSendsItsWriteEveryIteration(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	srv := newSlowReceiver(t)
	srv.hold.Store(false)
	r := actionRig(t, strings.Replace(writeSource(writeInALoop, srv.URL, "POST"), "iter.iteration < 1", "iter.iteration < 3", 1))

	r.complete(r.start())

	require.EqualValues(t, 3, srv.got.Load())
}
