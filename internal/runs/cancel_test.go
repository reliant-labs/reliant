// Copyright (c) 2025 Reliant Labs
package runs

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/converter"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// cancellingTemporal is a Temporal client that can cancel cooperatively. Each
// query answers from endingAfter: the run reports ending from that query on (0
// = never); queryErr makes every query fail, as a worker too old to know the
// query would.
type cancellingTemporal struct {
	*fakeTemporal
	cancelled   []string
	cancelErr   error
	queries     int
	endingAfter int
	queryErr    error
	// closeOnQuery, when > 0, flips Describe to a closed status from that
	// query on, for a run that closes without answering.
	closeOnQuery int
	// onQuery, when set, runs on every query with its 1-based number: a run
	// whose completion code writes its row as it goes.
	onQuery func(n int)
	// onDescribe, likewise for every Describe: the settle phase reads only
	// Temporal's state, so a run that moves while it is settling moves here.
	onDescribe func(n int)
	describes  int
}

func (c *cancellingTemporal) DescribeWorkflowExecution(ctx context.Context, workflowID, runID string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	c.describes++
	if c.onDescribe != nil {
		c.onDescribe(c.describes)
	}
	return c.fakeTemporal.DescribeWorkflowExecution(ctx, workflowID, runID)
}

// fakeClock is the service's clock in these tests: sleeping advances it, so
// no assertion depends on wall time and every wait ends at once.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time                           { return c.t }
func (c *fakeClock) sleep(_ context.Context, d time.Duration) { c.t = c.t.Add(d) }

// waited is how much clock time the waits consumed.
func (c *fakeClock) waited() time.Duration { return c.t.Sub(clockEpoch) }

var clockEpoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func (c *cancellingTemporal) CancelWorkflow(_ context.Context, workflowID, _ string) error {
	c.cancelled = append(c.cancelled, workflowID)
	return c.cancelErr
}

func (c *cancellingTemporal) QueryWorkflow(_ context.Context, _, _, queryType string, _ ...interface{}) (converter.EncodedValue, error) {
	c.queries++
	if c.onQuery != nil {
		c.onQuery(c.queries)
	}
	if c.closeOnQuery > 0 && c.queries >= c.closeOnQuery {
		c.status = enumspb.WORKFLOW_EXECUTION_STATUS_CANCELED
	}
	if queryType != model.RunStopQuery {
		return nil, errors.New("unknown query " + queryType)
	}
	if c.queryErr != nil {
		return nil, c.queryErr
	}
	return stopValue{model.RunStopState{Ending: c.endingAfter > 0 && c.queries >= c.endingAfter}}, nil
}

// stopValue is a query result holding a RunStopState.
type stopValue struct{ state model.RunStopState }

func (v stopValue) HasValue() bool { return true }

func (v stopValue) Get(valuePtr interface{}) error {
	ptr, ok := valuePtr.(*model.RunStopState)
	if !ok {
		return errors.New("stopValue holds a RunStopState")
	}
	*ptr = v.state
	return nil
}

// Budgets of the cancel waits in these tests, on the fake clock.
const (
	testGrace  = 15 * time.Second
	testSettle = 30 * time.Second
	testPoll   = time.Second
)

func cancelFixture(t *testing.T) (*fakeRepo, *cancellingTemporal, *Service, *fakeClock) {
	t.Helper()
	repo, temporal, pause, _ := fixture(t)
	repo.workflow = &db.Workflow{ID: "wf-1", Status: db.Active()}
	c := &cancellingTemporal{fakeTemporal: temporal}
	svc := New(Deps{Repo: repo, Locks: repo, Chats: repo, Resolver: repo, Workflows: repo, Questions: repo, Temporal: c, Pause: pause, Waits: repo})
	clock := &fakeClock{t: clockEpoch}
	svc.cancelGrace, svc.cancelSettle, svc.cancelPoll = testGrace, testSettle, testPoll
	svc.now, svc.sleep = clock.now, clock.sleep
	return repo, c, svc, clock
}

// The ordinary cancel: the run acknowledges, writes its own cancelled row
// (status and cascade in one commit) and closes. It is cancelled, not
// terminated, its row is not written over, and Terminate returns as soon as
// the execution closes, not at the end of the settle budget.
func TestTerminate_RunThatEndsWritesItsRowAndClosesIsCancelledNotTerminated(t *testing.T) {
	repo, temporal, svc, clock := cancelFixture(t)
	temporal.endingAfter = 1
	temporal.onDescribe = func(n int) {
		// Describe 1 is Terminate's own liveness read; the run commits its
		// row and closes two settle polls later.
		if n == 3 {
			repo.workflow.Status = db.Cancelled()
			temporal.status = enumspb.WORKFLOW_EXECUTION_STATUS_CANCELED
		}
	}

	require.NoError(t, svc.Terminate(context.Background(), "chat-1"))

	assert.Equal(t, []string{"wf-1"}, temporal.cancelled)
	assert.Empty(t, temporal.terminated, "a run that is ending on its own must not be terminated: that cuts off its cleanup")
	assert.Empty(t, repo.casCalls, "the run wrote its own cancelled status")
	assert.Empty(t, repo.updatedStatuses, "and Terminate did not write over it")
	assert.Equal(t, db.StopReasonCancelled, repo.cascadedReason, "the cascade is re-asserted at the row's own reason")
	assert.Less(t, clock.waited(), testSettle, "settled when the execution closed, not when the budget ran out")
	assert.Equal(t, []string{"wf-1"}, repo.deletedCheckpoints, "the next message must still start a fresh run")
	assert.Equal(t, []string{"chat-1|"}, repo.clearedUsageLimit)
}

// A terminal row is not settlement: the run writes its row before it stops
// executing. A completion that raced the cancel commits `completed` while it
// still runs; Terminate keeps waiting for the execution to close, and then
// lets the completion stand — the cancel never overwrites how the run ended —
// with its cascade re-asserted at the completed reason.
func TestTerminate_CompletionThatRacedTheCancelStandsAndIsWaitedOut(t *testing.T) {
	repo, temporal, svc, _ := cancelFixture(t)
	temporal.endingAfter = 1
	// The completion's terminal write lands before the cancel is even
	// acknowledged; the execution keeps running its bookkeeping until
	// Describe 6.
	repo.workflow.Status = db.Completed()
	temporal.onDescribe = func(n int) {
		if n == 6 {
			temporal.status = enumspb.WORKFLOW_EXECUTION_STATUS_COMPLETED
		}
	}

	require.NoError(t, svc.Terminate(context.Background(), "chat-1"))

	assert.GreaterOrEqual(t, temporal.describes, 6, "a terminal row while the execution is open is not settled: Terminate waits for the close")
	assert.Empty(t, temporal.terminated)
	assert.Empty(t, repo.casCalls, "the completion is the run's verdict")
	assert.Empty(t, repo.updatedStatuses, "and the cancel does not overwrite it")
	assert.Equal(t, db.StopReasonCompleted, repo.cascadedReason, "its cascade is re-asserted at its own reason, not as a cancel")
	assert.Equal(t, db.StopReasonCompleted, repo.cascadedThread)
}

// A terminal row whose execution never closes within the budget is still
// executing: it is not settled, it is not terminated, and nothing is written
// over it. Terminate gives it the whole settle budget, then leaves it.
func TestTerminate_TerminalRowWhileTheExecutionStaysOpenIsNotSettled(t *testing.T) {
	repo, temporal, svc, clock := cancelFixture(t)
	temporal.endingAfter = 1
	repo.workflow.Status = db.Completed()

	require.NoError(t, svc.Terminate(context.Background(), "chat-1"))

	assert.GreaterOrEqual(t, clock.waited(), testSettle, "it waited the settle budget out rather than taking the row's word")
	assert.Empty(t, temporal.terminated)
	assert.Empty(t, repo.updatedStatuses)
	assert.Zero(t, repo.cascadedReason, "nothing is reconciled for a run still executing")
}

// The review's case: the run says it is ending — the query is answered the
// moment its completion defer starts — and then its execution CLOSES without
// its row having been written (it completed concurrently with the cancel, or
// its status write failed). Terminate must not return as though the database
// agreed: it reconciles the row, as it does for a run it found closed.
func TestTerminate_RunThatAcknowledgesThenClosesWithItsRowLiveIsReconciled(t *testing.T) {
	repo, temporal, svc, _ := cancelFixture(t)
	temporal.endingAfter = 1
	temporal.closeOnQuery = 1

	require.NoError(t, svc.Terminate(context.Background(), "chat-1"))

	assert.Empty(t, temporal.terminated, "the execution is closed: there is nothing to terminate")
	assert.Equal(t, db.Cancelled(), repo.updatedStatuses["wf-1"], "the row the run left live is moved to cancelled")
	assert.Equal(t, db.StopReasonCancelled, repo.cascadedReason, "with its cascade")
	assert.Equal(t, db.StopReasonCancelled, repo.cascadedThread)
}

// A run still running its finally handler when the settle wait ends is live
// in Temporal and live in the database, which agree: it is left to finish its
// cleanup and write its own status, never terminated mid-handler, and its row
// is not written over by the caller.
func TestTerminate_RunStillCleaningUpIsLeftToFinish(t *testing.T) {
	repo, temporal, svc, clock := cancelFixture(t)
	temporal.endingAfter = 1

	require.NoError(t, svc.Terminate(context.Background(), "chat-1"))

	assert.Empty(t, temporal.terminated)
	assert.Empty(t, repo.casCalls, "the run, still executing, owns its terminal write")
	assert.Empty(t, repo.updatedStatuses, "and nothing writes over its row")
	assert.GreaterOrEqual(t, clock.waited(), testSettle)
}

// A worker that does not know the query still lets Terminate see the run
// close, and the row it left is reconciled.
func TestTerminate_RunThatClosesWithoutAnsweringIsNotTerminated(t *testing.T) {
	repo, temporal, svc, _ := cancelFixture(t)
	temporal.queryErr = errors.New("unknown queryType get_run_stop")
	temporal.closeOnQuery = 2

	require.NoError(t, svc.Terminate(context.Background(), "chat-1"))

	assert.Equal(t, []string{"wf-1"}, temporal.cancelled)
	assert.Empty(t, temporal.terminated)
	assert.Equal(t, db.Cancelled(), repo.updatedStatuses["wf-1"])
}

// A run that never observes the cancel is terminated after the grace, with the
// bookkeeping a terminate needs.
func TestTerminate_RunThatIgnoresTheCancelIsTerminatedAfterTheGrace(t *testing.T) {
	repo, temporal, svc, _ := cancelFixture(t)

	require.NoError(t, svc.Terminate(context.Background(), "chat-1"))

	assert.Equal(t, []string{"wf-1"}, temporal.cancelled)
	assert.Equal(t, []string{"wf-1"}, temporal.terminated)
	require.Len(t, repo.casCalls, 1)
	assert.Equal(t, db.Cancelled(), repo.casCalls[0].NewStatus)
	assert.Equal(t, db.StopReasonCancelled, repo.cascadedReason)
}

func TestTerminate_CancelRequestThatFailsFallsBackToTerminate(t *testing.T) {
	_, temporal, svc, _ := cancelFixture(t)
	temporal.cancelErr = errors.New("unavailable")

	require.NoError(t, svc.Terminate(context.Background(), "chat-1"))

	assert.Equal(t, []string{"wf-1"}, temporal.terminated)
	assert.Zero(t, temporal.queries, "a cancel that was never delivered is not waited on")
}

// A second cancel of a run already running its cleanup must not terminate it:
// an agent that retries control_run cancel would otherwise cut off the very
// cleanup the first cancel started.
func TestTerminate_SecondCancelDuringCleanupDoesNotTerminate(t *testing.T) {
	_, temporal, svc, _ := cancelFixture(t)
	temporal.endingAfter = 1

	require.NoError(t, svc.Terminate(context.Background(), "chat-1"))
	require.NoError(t, svc.Terminate(context.Background(), "chat-1"))

	assert.Equal(t, []string{"wf-1", "wf-1"}, temporal.cancelled)
	assert.Empty(t, temporal.terminated)
}

// A run Temporal already reports closed is reconciled as before; nothing is
// cancelled.
func TestTerminate_ClosedRunIsNotCancelled(t *testing.T) {
	_, temporal, svc, _ := cancelFixture(t)
	temporal.status = enumspb.WORKFLOW_EXECUTION_STATUS_COMPLETED

	require.NoError(t, svc.Terminate(context.Background(), "chat-1"))

	assert.Empty(t, temporal.cancelled)
	assert.Empty(t, temporal.terminated)
}

// queuedFixture is a run that failed waiting for its machine, whose message is
// queued: a delivery starts it again when the machine connects.
func queuedFixture(t *testing.T) (*fakeRepo, *cancellingTemporal, *Service) {
	t.Helper()
	repo, temporal, svc, _ := cancelFixture(t)
	repo.workflow.Status = db.Failed()
	repo.workflow.Thread = "thread-1"
	repo.queued = true
	temporal.status = enumspb.WORKFLOW_EXECUTION_STATUS_FAILED
	return repo, temporal, svc
}

func TestTerminate_QueuedRunIsCancelledAndNoLongerQueued(t *testing.T) {
	repo, temporal, svc := queuedFixture(t)

	require.NoError(t, svc.Terminate(context.Background(), "chat-1"))

	assert.Equal(t, db.Cancelled(), repo.workflow.Status)
	assert.False(t, repo.queued)
	assert.Equal(t, db.StopReasonCancelled, repo.cascadedReason)
	assert.Equal(t, db.StopReasonCancelled, repo.cascadedThread)
	assert.Equal(t, []string{"chat-1|thread-1"}, repo.unreadMail, "no run will read what was waiting for it")
	assert.Equal(t, []string{"wf-1"}, repo.deletedCheckpoints)
	assert.Equal(t, 1, repo.locks, "status and marker change under the lock a delivery holds")
	assert.Zero(t, repo.held)
	assert.Empty(t, temporal.cancelled, "nothing is executing")
	assert.Empty(t, temporal.terminated)
}

// A failed run that is not queued has ended; the cancel does not rewrite how.
func TestTerminate_FailedRunThatIsNotQueuedStaysFailed(t *testing.T) {
	repo, _, svc := queuedFixture(t)
	repo.queued = false

	require.NoError(t, svc.Terminate(context.Background(), "chat-1"))

	assert.Equal(t, db.Failed(), repo.workflow.Status)
	assert.Empty(t, repo.casCalls)
	assert.Zero(t, repo.cascadedReason)
	assert.Empty(t, repo.unreadMail)
	assert.Zero(t, repo.held)
}

// A cancel that could not be recorded says so: the run would still start when
// its machine connects. Nothing else has been touched, so it can be repeated.
func TestTerminate_QueuedRunThatCannotBeCancelledIsAnError(t *testing.T) {
	for name, breakIt := range map[string]func(*fakeRepo){
		"the marker cannot be cleared": func(r *fakeRepo) { r.queuedErr = errors.New("db down") },
		"the status cannot be written": func(r *fakeRepo) { r.casErr = errors.New("db down") },
		"the mail cannot be resolved":  func(r *fakeRepo) { r.mailErr = errors.New("db down") },
		"the lock cannot be had":       func(r *fakeRepo) { r.lockErr = errors.New("lock timeout") },
	} {
		t.Run(name, func(t *testing.T) {
			repo, _, svc := queuedFixture(t)
			breakIt(repo)

			require.Error(t, svc.Terminate(context.Background(), "chat-1"))

			assert.True(t, repo.queued, "as it was: all of it is one commit")
			assert.Equal(t, db.Failed(), repo.workflow.Status)
			assert.Empty(t, repo.deletedCheckpoints)
			assert.Zero(t, repo.held)
		})
	}
}

// The cancel of a live run waits for it to stop, up to 45 seconds, and holds
// no lock meanwhile: a person's send would wait behind it.
func TestTerminate_HoldsNoLockWhileARunStops(t *testing.T) {
	repo, temporal, svc, _ := cancelFixture(t)
	temporal.closeOnQuery = 2
	held := 0
	temporal.onQuery = func(int) { held += repo.held }

	require.NoError(t, svc.Terminate(context.Background(), "chat-1"))

	assert.NotZero(t, temporal.queries)
	assert.Zero(t, held)
}

// queuesItself is a live run that gives up on its machine, and is queued for
// it, as it is cancelled.
func queuesItself(t *testing.T) (*fakeRepo, *cancellingTemporal, *Service) {
	t.Helper()
	repo, temporal, svc, _ := cancelFixture(t)
	repo.workflow.Thread = "thread-1"
	temporal.runID = "run-1"
	temporal.closeOnQuery = 1
	temporal.onQuery = func(int) {
		repo.workflow.Status = db.Failed()
		repo.queued = true
	}
	return repo, temporal, svc
}

func TestTerminate_RunThatQueuesItselfAsItIsCancelledDoesNotStayQueued(t *testing.T) {
	repo, _, svc := queuesItself(t)

	require.NoError(t, svc.Terminate(context.Background(), "chat-1"))

	assert.Equal(t, db.Cancelled(), repo.workflow.Status)
	assert.False(t, repo.queued)
	assert.Equal(t, []string{"chat-1|thread-1"}, repo.unreadMail)
	assert.Equal(t, 1, repo.locks)
	assert.Zero(t, repo.held)
}

// If that cannot be put right, the caller is told, and a second cancel does it.
func TestTerminate_RunThatQueuesItselfAndCannotBeSettledIsAnErrorUntilCancelledAgain(t *testing.T) {
	down := errors.New("down")
	for name, tc := range map[string]struct {
		fail, recover func(*fakeRepo, *cancellingTemporal)
	}{
		"the marker cannot be cleared": {
			func(r *fakeRepo, _ *cancellingTemporal) { r.queuedErr = down },
			func(r *fakeRepo, _ *cancellingTemporal) { r.queuedErr = nil },
		},
		"the lock cannot be had": {
			func(r *fakeRepo, _ *cancellingTemporal) { r.lockErr = down },
			func(r *fakeRepo, _ *cancellingTemporal) { r.lockErr = nil },
		},
		"the row cannot be read": {
			func(r *fakeRepo, _ *cancellingTemporal) { r.workflowErr = down },
			func(r *fakeRepo, _ *cancellingTemporal) { r.workflowErr = nil },
		},
		// It stays down: the second cancel needs no answer from it.
		"Temporal cannot say which execution it is": {
			func(r *fakeRepo, c *cancellingTemporal) { r.onLock = func() { c.err = down } },
			func(*fakeRepo, *cancellingTemporal) {},
		},
	} {
		t.Run(name, func(t *testing.T) {
			repo, temporal, svc := queuesItself(t)
			queue := temporal.onQuery
			temporal.onQuery = func(n int) {
				queue(n)
				if n == 1 {
					tc.fail(repo, temporal)
				}
			}

			require.Error(t, svc.Terminate(context.Background(), "chat-1"))

			assert.True(t, repo.queued)
			assert.Equal(t, db.Failed(), repo.workflow.Status)
			assert.Empty(t, repo.unreadMail)
			assert.Zero(t, repo.held)

			tc.recover(repo, temporal)
			require.NoError(t, svc.Terminate(context.Background(), "chat-1"))
			assert.False(t, repo.queued)
			assert.Equal(t, db.Cancelled(), repo.workflow.Status)
		})
	}
}

// The same when Temporal could not be read at the start, so that it is not
// known which execution was stopped.
func TestTerminate_RunThatQueuesItselfWithTemporalDownIsAnErrorUntilCancelledAgain(t *testing.T) {
	repo, temporal, svc, _ := cancelFixture(t)
	temporal.runID = "run-1"
	temporal.err = errors.New("temporal down")
	temporal.onDescribe = func(n int) {
		if n == 1 {
			repo.workflow.Status = db.Failed()
			repo.queued = true
		}
	}

	// Temporal is back for the second look: that still does not say which
	// execution was stopped.
	repo.onLock = func() { temporal.err = nil }

	require.Error(t, svc.Terminate(context.Background(), "chat-1"))
	assert.Equal(t, []string{"wf-1"}, temporal.terminated, "it is stopped all the same")
	assert.True(t, repo.queued)

	require.NoError(t, svc.Terminate(context.Background(), "chat-1"))
	assert.False(t, repo.queued)
	assert.Equal(t, db.Cancelled(), repo.workflow.Status)
}

// A row that cannot be read does not keep a live run from being stopped; the
// caller learns that how it ended is not known.
func TestTerminate_StopsALiveRunWhoseRowCannotBeRead(t *testing.T) {
	repo, temporal, svc, _ := cancelFixture(t)
	repo.workflowErr = errors.New("db down")
	temporal.closeOnQuery = 1

	require.Error(t, svc.Terminate(context.Background(), "chat-1"))

	assert.Equal(t, []string{"wf-1"}, temporal.cancelled)
}

// A failed run that is not queued is a success whatever Temporal can say.
func TestTerminate_FailedRunThatIsNotQueuedNeedsNoTemporal(t *testing.T) {
	repo, temporal, svc := queuedFixture(t)
	repo.queued = false
	temporal.err = errors.New("temporal down")

	require.NoError(t, svc.Terminate(context.Background(), "chat-1"))

	assert.Equal(t, db.Failed(), repo.workflow.Status)
}

// A chat whose run has no row has nothing to cancel.
func TestTerminate_NoRowIsNothingToCancel(t *testing.T) {
	repo, temporal, svc := queuedFixture(t)
	repo.workflowErr = fmt.Errorf("%w: wf-1", svcerr.NotFound("workflow"))
	temporal.notFound = true

	require.NoError(t, svc.Terminate(context.Background(), "chat-1"))

	assert.Empty(t, repo.casCalls)
}

// A message sent while the run was being stopped can have started another run
// under the same workflow id. That one is not this cancel's.
func TestTerminate_LeavesTheRunStartedSince(t *testing.T) {
	repo, temporal, svc, _ := cancelFixture(t)
	temporal.runID = "run-1"
	temporal.closeOnQuery = 1
	temporal.onDescribe = func(int) {
		if temporal.status != enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING {
			temporal.runID = "run-2"
			repo.workflow.Status = db.Failed()
			repo.queued = true
		}
	}

	require.NoError(t, svc.Terminate(context.Background(), "chat-1"))

	assert.Equal(t, db.Failed(), repo.workflow.Status)
	assert.True(t, repo.queued)
	assert.Empty(t, repo.unreadMail)
	assert.Zero(t, repo.held)
}

// A marker left on a run that completed owes nothing: the run stays completed.
func TestTerminate_CompletedRunWithALeftoverMarkerStaysCompleted(t *testing.T) {
	repo, _, svc := queuedFixture(t)
	// It completes between the first read of the row and the one under the lock.
	repo.onLock = func() { repo.workflow.Status = db.Completed() }

	require.NoError(t, svc.Terminate(context.Background(), "chat-1"))

	assert.Equal(t, 1, repo.locks)
	assert.Equal(t, db.Completed(), repo.workflow.Status)
	assert.True(t, repo.queued)
	assert.Zero(t, repo.cascadedReason)
}
