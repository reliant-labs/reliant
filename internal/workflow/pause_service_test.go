// Copyright (c) 2025 Reliant Labs
package workflow

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/workflow/machinewait"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --- Mock Temporal client for PauseService tests ---

type mockPauseTemporalClient struct {
	client.Client // embed to satisfy the full interface

	signalErr    error
	signalCalls  []signalCall
	describeResp *workflowservice.DescribeWorkflowExecutionResponse
	describeErr  error

	historyEvents []*historypb.HistoryEvent
	resetResp     *workflowservice.ResetWorkflowExecutionResponse
	resetErr      error
	resetCalled   bool
	resetRequest  *workflowservice.ResetWorkflowExecutionRequest

	// afterSignal, when set, runs once a signal is delivered: the woken run
	// acting before the caller's next statement does.
	afterSignal func(signalName string)
}

type signalCall struct {
	workflowID string
	runID      string
	signalName string
	arg        interface{}
}

func (m *mockPauseTemporalClient) SignalWorkflow(
	_ context.Context, workflowID, runID, signalName string, arg interface{},
) error {
	m.signalCalls = append(m.signalCalls, signalCall{
		workflowID: workflowID,
		runID:      runID,
		signalName: signalName,
		arg:        arg,
	})
	// signalErr models the LIVE-execution signal (runID == ""). A signal to a
	// specific run (the post-reset re-signal) always succeeds — that run is fresh.
	if runID == "" && m.signalErr != nil {
		return m.signalErr
	}
	if m.afterSignal != nil {
		m.afterSignal(signalName)
	}
	return nil
}

func (m *mockPauseTemporalClient) DescribeWorkflowExecution(
	_ context.Context, workflowID, _ string,
) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	return m.describeResp, m.describeErr
}

func (m *mockPauseTemporalClient) GetWorkflowHistory(
	_ context.Context, _ string, _ string, _ bool, _ enumspb.HistoryEventFilterType,
) client.HistoryEventIterator {
	return &mockHistoryIterator{events: m.historyEvents}
}

func (m *mockPauseTemporalClient) ResetWorkflowExecution(
	_ context.Context, req *workflowservice.ResetWorkflowExecutionRequest,
) (*workflowservice.ResetWorkflowExecutionResponse, error) {
	m.resetCalled = true
	m.resetRequest = req
	return m.resetResp, m.resetErr
}

// closedDescribe builds a Describe response for a closed run with the given
// status, run ID, and history length.
func closedDescribe(status enumspb.WorkflowExecutionStatus, runID string, historyLen int64) *workflowservice.DescribeWorkflowExecutionResponse {
	return &workflowservice.DescribeWorkflowExecutionResponse{
		WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{
			Execution:     &commonpb.WorkflowExecution{WorkflowId: "wf-1", RunId: runID},
			Status:        status,
			HistoryLength: historyLen,
		},
	}
}

// --- Mock DB repository for PauseService tests ---

type mockPauseRepo struct {
	PauseStore // embedded nil: a method the fake does not override panics

	updatedStatuses map[string]db.WorkflowStatus
	updateErr       error
	cascadedReason  db.WorkflowStopReason
	// cascadedThreadStatus is the status the thread cascade received — the
	// thread-lifecycle half of the same terminal repair.
	cascadedThreadReason db.WorkflowStopReason

	// reviveCalls records every ReviveSubtreeLiveAt, and callOrder records
	// the sequence of repo writes. Order is the assertion that matters here:
	// a reconciler pass that observes the root Active while its children
	// still read failed writes false "the parent had already exited"
	// reports, so the revival has to land FIRST.
	reviveCalls []reviveCall
	reviveErr   error
	callOrder   []string

	// pausedForMachine is the chat -> mark state SetChatPausedForMachine keeps.
	pausedForMachine map[string]bool

	// holds is what every chat is held for; holdsErr fails reading it.
	holds    []core.ChatHold
	holdsErr error

	// initialStatus is what a row reads before anything writes it; zero
	// reads as paused, the state a resume starts from.
	initialStatus db.WorkflowStatus
}

// The fake keeps state (call order, the paused-for-machine marks), so it stays
// a fake rather than a MockPauseStore.
var _ PauseStore = (*mockPauseRepo)(nil)

type reviveCall struct {
	rootWorkflowID string
	at             time.Time
}

func newMockPauseRepo() *mockPauseRepo {
	return &mockPauseRepo{
		updatedStatuses: make(map[string]db.WorkflowStatus),
	}
}

func (m *mockPauseRepo) UpdateWorkflowStatus(_ context.Context, id string, status db.WorkflowStatus) error {
	if m.updateErr != nil {
		return m.updateErr
	}
	m.callOrder = append(m.callOrder, "UpdateWorkflowStatus:"+id)
	m.updatedStatuses[id] = status
	return nil
}

// status is the row's current status: the last one written, else
// initialStatus.
func (m *mockPauseRepo) status(id string) db.WorkflowStatus {
	if s, ok := m.updatedStatuses[id]; ok {
		return s
	}
	if m.initialStatus == (db.WorkflowStatus{}) {
		return db.Paused()
	}
	return m.initialStatus
}

// newPauseServiceOver builds a PauseService that writes and reads repo.
func newPauseServiceOver(tc client.Client, repo *mockPauseRepo) *PauseService {
	return NewPauseService(PauseServiceDeps{Temporal: tc, Store: repo, Workflows: repo, Updates: repo})
}

func (m *mockPauseRepo) LockChatForDecision(context.Context, string) (func(), error) {
	return func() {}, nil
}

func (m *mockPauseRepo) ListChatHolds(context.Context, string) ([]core.ChatHold, error) {
	return m.holds, m.holdsErr
}

func (m *mockPauseRepo) ListRunHolds(context.Context, string) ([]core.ChatHold, error) {
	return m.holds, m.holdsErr
}

func (m *mockPauseRepo) LoadWorkflow(_ context.Context, id string) (*db.Workflow, error) {
	return &db.Workflow{ID: id, Status: m.status(id)}, nil
}

func (m *mockPauseRepo) CompareAndSwapWorkflowStatus(_ context.Context, id string, newStatus, expected db.WorkflowStatus) (bool, error) {
	if m.updateErr != nil {
		return false, m.updateErr
	}
	if m.status(id) != expected {
		return false, nil
	}
	m.callOrder = append(m.callOrder, "CompareAndSwapWorkflowStatus:"+id)
	m.updatedStatuses[id] = newStatus
	return true, nil
}

func (m *mockPauseRepo) ReviveSubtreeLiveAt(_ context.Context, rootWorkflowID string, at time.Time) (int64, int64, error) {
	m.callOrder = append(m.callOrder, "ReviveSubtreeLiveAt:"+rootWorkflowID)
	m.reviveCalls = append(m.reviveCalls, reviveCall{rootWorkflowID: rootWorkflowID, at: at})
	if m.reviveErr != nil {
		return 0, 0, m.reviveErr
	}
	return 2, 3, nil
}

func (m *mockPauseRepo) EmitChatRefetch(_ context.Context, chatID string, refetchType db.RefetchType) error {
	m.callOrder = append(m.callOrder, "EmitChatRefetch:"+chatID+":"+string(refetchType))
	return nil
}

func (m *mockPauseRepo) CascadeTerminalStatusToDescendants(_ context.Context, _ string, reason db.WorkflowStopReason) error {
	m.cascadedReason = reason
	return nil
}

func (m *mockPauseRepo) CascadeTerminalStatusToThreadSubtree(_ context.Context, _ string, reason db.WorkflowStopReason) error {
	m.cascadedThreadReason = reason
	return nil
}

func (m *mockPauseRepo) PauseRunningWorkflowsByChat(_ context.Context, _ string) error {
	return nil
}

// RunTx runs f inline; the mock has no transactions.
func (m *mockPauseRepo) RunTx(ctx context.Context, _ orm.TxPolicy, f func(context.Context) error) error {
	return f(ctx)
}

func (m *mockPauseRepo) SetChatPausedForMachine(_ context.Context, chatID string, paused bool) (bool, error) {
	if m.pausedForMachine == nil {
		m.pausedForMachine = map[string]bool{}
	}
	changed := m.pausedForMachine[chatID] != paused
	m.pausedForMachine[chatID] = paused
	return changed, nil
}

func (m *mockPauseRepo) ResumeWorkflowsByChat(_ context.Context, _ string) error {
	return nil
}

// =========================================================================
// isWorkflowAlreadyDoneErr tests
// =========================================================================

func TestIsWorkflowAlreadyDoneErr_AlreadyCompleted(t *testing.T) {
	err := fmt.Errorf("workflow execution already completed")
	assert.True(t, isWorkflowAlreadyDoneErr(err))
}

func TestIsWorkflowAlreadyDoneErr_NotFound(t *testing.T) {
	err := fmt.Errorf("workflow not found")
	assert.True(t, isWorkflowAlreadyDoneErr(err))
}

func TestIsWorkflowAlreadyDoneErr_NotFoundCamelCase(t *testing.T) {
	err := fmt.Errorf("rpc error: code = NotFound")
	assert.True(t, isWorkflowAlreadyDoneErr(err))
}

func TestIsWorkflowAlreadyDoneErr_WorkflowNotFound(t *testing.T) {
	err := fmt.Errorf("WorkflowNotFound: workflow wf-123 not available")
	assert.True(t, isWorkflowAlreadyDoneErr(err))
}

func TestIsWorkflowAlreadyDoneErr_GenuineError(t *testing.T) {
	err := fmt.Errorf("connection refused")
	assert.False(t, isWorkflowAlreadyDoneErr(err))
}

func TestIsWorkflowAlreadyDoneErr_TimeoutError(t *testing.T) {
	err := fmt.Errorf("context deadline exceeded")
	assert.False(t, isWorkflowAlreadyDoneErr(err))
}

// =========================================================================
// PauseWorkflow tests
// =========================================================================

func TestPauseWorkflow_Success(t *testing.T) {
	tc := &mockPauseTemporalClient{}
	repo := newMockPauseRepo()
	ps := NewPauseService(PauseServiceDeps{Temporal: tc, Store: repo, Workflows: repo, Updates: repo})

	err := ps.PauseWorkflow(context.Background(), "wf-1", "chat-1", "user paused")
	require.NoError(t, err)

	// Should have sent signal.pause
	require.Len(t, tc.signalCalls, 1)
	assert.Equal(t, "wf-1", tc.signalCalls[0].workflowID)
	assert.Equal(t, SignalPause, tc.signalCalls[0].signalName)

	// DB should be updated to paused
	assert.Equal(t, db.Paused(), repo.updatedStatuses["wf-1"])
}

func TestPauseWorkflow_AlreadyCompleted_ReconcilesAndReturnsNil(t *testing.T) {
	tc := &mockPauseTemporalClient{
		signalErr: fmt.Errorf("workflow execution already completed"),
		describeResp: &workflowservice.DescribeWorkflowExecutionResponse{
			WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{
				Status: enumspb.WORKFLOW_EXECUTION_STATUS_COMPLETED,
			},
		},
	}
	repo := newMockPauseRepo()
	ps := NewPauseService(PauseServiceDeps{Temporal: tc, Store: repo, Workflows: repo, Updates: repo})

	err := ps.PauseWorkflow(context.Background(), "wf-1", "chat-1", "user paused")
	require.NoError(t, err, "should return nil when workflow already completed")

	// DB should be reconciled to completed
	assert.Equal(t, db.Completed(), repo.updatedStatuses["wf-1"])
}

func TestPauseWorkflow_NotFound_ReconcilesAndReturnsNil(t *testing.T) {
	tc := &mockPauseTemporalClient{
		signalErr:   fmt.Errorf("workflow not found"),
		describeErr: fmt.Errorf("workflow not found"),
	}
	repo := newMockPauseRepo()
	ps := NewPauseService(PauseServiceDeps{Temporal: tc, Store: repo, Workflows: repo, Updates: repo})

	err := ps.PauseWorkflow(context.Background(), "wf-1", "chat-1", "user paused")
	require.NoError(t, err, "should return nil when workflow not found")

	// When describe also fails, reconcile defaults to completed
	assert.Equal(t, db.Completed(), repo.updatedStatuses["wf-1"])
}

func TestPauseWorkflow_FailedWorkflow_ReconcilesCorrectStatus(t *testing.T) {
	tc := &mockPauseTemporalClient{
		signalErr: fmt.Errorf("workflow execution already completed"),
		describeResp: &workflowservice.DescribeWorkflowExecutionResponse{
			WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{
				Status: enumspb.WORKFLOW_EXECUTION_STATUS_FAILED,
			},
		},
	}
	repo := newMockPauseRepo()
	ps := NewPauseService(PauseServiceDeps{Temporal: tc, Store: repo, Workflows: repo, Updates: repo})

	err := ps.PauseWorkflow(context.Background(), "wf-1", "chat-1", "user paused")
	require.NoError(t, err)

	// Should reconcile to failed, not completed
	assert.Equal(t, db.Failed(), repo.updatedStatuses["wf-1"])
	// The thread cascade must travel with the workflow cascade and carry the
	// SAME status. Threads are not a workflows row, so a terminal repair that
	// only cascaded workflows left the thread at running forever — 288 rows
	// measured live (dev-docs/incidents/2026-08-12-spawn-history-cap.md).
	assert.Equal(t, db.StopReasonFailed, repo.cascadedReason)
	assert.Equal(t, db.StopReasonFailed, repo.cascadedThreadReason,
		"a thread under a failed run is failed, not completed — the thread cascade must inherit the run's actual status")
}

func TestPauseWorkflow_CancelledWorkflow_ReconcilesCorrectStatus(t *testing.T) {
	tc := &mockPauseTemporalClient{
		signalErr: fmt.Errorf("workflow execution already completed"),
		describeResp: &workflowservice.DescribeWorkflowExecutionResponse{
			WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{
				Status: enumspb.WORKFLOW_EXECUTION_STATUS_CANCELED,
			},
		},
	}
	repo := newMockPauseRepo()
	ps := NewPauseService(PauseServiceDeps{Temporal: tc, Store: repo, Workflows: repo, Updates: repo})

	err := ps.PauseWorkflow(context.Background(), "wf-1", "chat-1", "user paused")
	require.NoError(t, err)

	assert.Equal(t, db.Cancelled(), repo.updatedStatuses["wf-1"])
}

func TestPauseWorkflow_GenuineError_ReturnsError(t *testing.T) {
	tc := &mockPauseTemporalClient{
		signalErr: fmt.Errorf("connection refused"),
	}
	repo := newMockPauseRepo()
	ps := NewPauseService(PauseServiceDeps{Temporal: tc, Store: repo, Workflows: repo, Updates: repo})

	err := ps.PauseWorkflow(context.Background(), "wf-1", "chat-1", "user paused")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to send pause signal")
	assert.Contains(t, err.Error(), "connection refused")

	// DB should NOT be updated
	assert.Empty(t, repo.updatedStatuses)
}

func TestPauseWorkflow_DBUpdateFails_ReturnsError(t *testing.T) {
	tc := &mockPauseTemporalClient{} // signal succeeds
	repo := newMockPauseRepo()
	repo.updateErr = fmt.Errorf("database is locked")
	ps := NewPauseService(PauseServiceDeps{Temporal: tc, Store: repo, Workflows: repo, Updates: repo})

	err := ps.PauseWorkflow(context.Background(), "wf-1", "chat-1", "user paused")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to update workflow status")
}

// =========================================================================
// ResumeInterruptedWorkflow tests (reset-and-replay decision)
// =========================================================================

// failedByActivityHistory: FAILED because activity A (scheduled at 5 by WFT#1 at
// 4) failed at 7. The reset point is event 4.
func failedByActivityHistory() []*historypb.HistoryEvent {
	return []*historypb.HistoryEvent{
		makeEvent(4, enumspb.EVENT_TYPE_WORKFLOW_TASK_COMPLETED),
		makeActivityScheduled(5),
		makeActivityFailed(7, 5),
		makeEvent(10, enumspb.EVENT_TYPE_WORKFLOW_TASK_COMPLETED),
		makeEvent(11, enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_FAILED),
	}
}

func TestResumeInterruptedWorkflow_Failed_ResetsResumesAndMarksRunning(t *testing.T) {
	tc := &mockPauseTemporalClient{
		describeResp:  closedDescribe(enumspb.WORKFLOW_EXECUTION_STATUS_FAILED, "old-run", 11),
		historyEvents: failedByActivityHistory(),
		resetResp:     &workflowservice.ResetWorkflowExecutionResponse{RunId: "new-run"},
	}
	repo := newMockPauseRepo()
	ps := NewPauseService(PauseServiceDeps{Temporal: tc, Store: repo, Workflows: repo, Updates: repo})
	ps.SetResetGuard(NewResetAttemptGuard(2))

	newRunID, err := ps.ResumeInterruptedWorkflow(context.Background(), "wf-1", "chat-1", nil)
	require.NoError(t, err)
	assert.Equal(t, "new-run", newRunID)

	require.True(t, tc.resetCalled, "should reset the closed execution")
	assert.Equal(t, int64(4), tc.resetRequest.WorkflowTaskFinishEventId, "reset before the failing activity")

	// Resume signal sent to the NEW run.
	require.Len(t, tc.signalCalls, 1)
	assert.Equal(t, "new-run", tc.signalCalls[0].runID)
	assert.Equal(t, SignalResume, tc.signalCalls[0].signalName)

	assert.Equal(t, db.Active(), repo.updatedStatuses["wf-1"])
	assert.Equal(t, 1, ps.resetGuard.Attempts("wf-1"), "a reset attempt is recorded")
}

// TestResumeInterruptedWorkflow_RevivesSubtreeBeforeMarkingRootActive is the
// 2026-09-29 incident's second half. Reset-and-replay rebuilds the root's
// in-flight sub-agents from their EXISTING rows, and those rows were stamped
// failed when the root was killed — but the only write that moves a row back
// to running is the "started" activity, which a child that was already
// running at the reset point never re-executes (it is in the replayed
// history). So the resume has to revive the subtree itself.
//
// Order is load-bearing, not tidiness. repairStrandedBackgroundSpawns skips a
// subtree whose root is awaiting resume; the moment the root reads Active with
// its children still failed, that guard stops applying and the sweep writes a
// false "sub-agent finished, but the thread that spawned it had already
// exited" report per child — into a unique index the real completion will
// later collide with. Nine seconds was enough, on the live system.
func TestResumeInterruptedWorkflow_RevivesSubtreeBeforeMarkingRootActive(t *testing.T) {
	resetPointTime := time.Date(2026, 9, 29, 4, 42, 54, 0, time.UTC)
	events := failedByActivityHistory()
	// The reset point this history selects is event 4; give it the instant
	// the revival predicate must receive.
	events[0].EventTime = timestamppb.New(resetPointTime)

	tc := &mockPauseTemporalClient{
		describeResp:  closedDescribe(enumspb.WORKFLOW_EXECUTION_STATUS_FAILED, "old-run", 11),
		historyEvents: events,
		resetResp:     &workflowservice.ResetWorkflowExecutionResponse{RunId: "new-run"},
	}
	repo := newMockPauseRepo()
	ps := NewPauseService(PauseServiceDeps{Temporal: tc, Store: repo, Workflows: repo, Updates: repo})

	_, err := ps.ResumeInterruptedWorkflow(context.Background(), "wf-1", "chat-1", nil)
	require.NoError(t, err)

	require.Len(t, repo.reviveCalls, 1, "the resume must revive the subtree it is resuming")
	assert.Equal(t, "wf-1", repo.reviveCalls[0].rootWorkflowID)
	assert.True(t, resetPointTime.Equal(repo.reviveCalls[0].at),
		"revive at the reset point's event time, got %v want %v", repo.reviveCalls[0].at, resetPointTime)

	reviveAt := indexOfCall(repo.callOrder, "ReviveSubtreeLiveAt:wf-1")
	activeAt := indexOfCall(repo.callOrder, "CompareAndSwapWorkflowStatus:wf-1")
	require.GreaterOrEqual(t, reviveAt, 0, "revive was never called: %v", repo.callOrder)
	require.GreaterOrEqual(t, activeAt, 0, "root was never marked active: %v", repo.callOrder)
	assert.Less(t, reviveAt, activeAt,
		"the subtree must be revived BEFORE the root reads Active: %v", repo.callOrder)

	// The timeline is a cached query; without a pulse the revived rows sit
	// behind a view that still says failed until something else refetches.
	assert.Contains(t, repo.callOrder, "EmitChatRefetch:chat-1:"+string(db.RefetchWorkflowExecutions))
}

// TestResumeInterruptedWorkflow_ReviveFailure_StillResumes: Temporal has
// already reset by this point, so refusing to resume over a bookkeeping
// failure would strand the chat for a reason the user cannot act on.
func TestResumeInterruptedWorkflow_ReviveFailure_StillResumes(t *testing.T) {
	tc := &mockPauseTemporalClient{
		describeResp:  closedDescribe(enumspb.WORKFLOW_EXECUTION_STATUS_FAILED, "old-run", 11),
		historyEvents: failedByActivityHistory(),
		resetResp:     &workflowservice.ResetWorkflowExecutionResponse{RunId: "new-run"},
	}
	repo := newMockPauseRepo()
	repo.reviveErr = errors.New("database is down")
	ps := NewPauseService(PauseServiceDeps{Temporal: tc, Store: repo, Workflows: repo, Updates: repo})

	newRunID, err := ps.ResumeInterruptedWorkflow(context.Background(), "wf-1", "chat-1", nil)
	require.NoError(t, err)
	assert.Equal(t, "new-run", newRunID)
	assert.Equal(t, db.Active(), repo.updatedStatuses["wf-1"], "the root still resumes")
}

// indexOfCall returns the position of a recorded repo call, or -1.
func indexOfCall(calls []string, want string) int {
	for i, c := range calls {
		if c == want {
			return i
		}
	}
	return -1
}

func TestResumeInterruptedWorkflow_NotFound_ReturnsNoReplayableHistory(t *testing.T) {
	tc := &mockPauseTemporalClient{describeErr: fmt.Errorf("workflow not found")}
	ps := newPauseServiceOver(tc, newMockPauseRepo())

	_, err := ps.ResumeInterruptedWorkflow(context.Background(), "wf-1", "chat-1", nil)
	assert.ErrorIs(t, err, ErrNoReplayableHistory)
	assert.False(t, tc.resetCalled)
}

func TestResumeInterruptedWorkflow_Running_NotEligible(t *testing.T) {
	tc := &mockPauseTemporalClient{
		describeResp: closedDescribe(enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING, "run", 5),
	}
	ps := newPauseServiceOver(tc, newMockPauseRepo())

	_, err := ps.ResumeInterruptedWorkflow(context.Background(), "wf-1", "chat-1", nil)
	assert.ErrorIs(t, err, ErrNoReplayableHistory, "a running execution is not reset-resumed here")
	assert.False(t, tc.resetCalled)
}

func TestResumeInterruptedWorkflow_Cancelled_NotEligible(t *testing.T) {
	tc := &mockPauseTemporalClient{
		describeResp: closedDescribe(enumspb.WORKFLOW_EXECUTION_STATUS_CANCELED, "run", 5),
	}
	ps := newPauseServiceOver(tc, newMockPauseRepo())

	_, err := ps.ResumeInterruptedWorkflow(context.Background(), "wf-1", "chat-1", nil)
	assert.ErrorIs(t, err, ErrNoReplayableHistory, "user-cancelled runs start fresh, not reset-resumed")
	assert.False(t, tc.resetCalled)
}

func TestResumeInterruptedWorkflow_GuardExhausted_FallsBack(t *testing.T) {
	tc := &mockPauseTemporalClient{
		describeResp:  closedDescribe(enumspb.WORKFLOW_EXECUTION_STATUS_FAILED, "old-run", 11),
		historyEvents: failedByActivityHistory(),
		resetResp:     &workflowservice.ResetWorkflowExecutionResponse{RunId: "new-run"},
	}
	ps := newPauseServiceOver(tc, newMockPauseRepo())
	guard := NewResetAttemptGuard(1)
	ps.SetResetGuard(guard)
	// Pre-exhaust the guard at the same history length (no progress).
	guard.Record("wf-1", 11)

	_, err := ps.ResumeInterruptedWorkflow(context.Background(), "wf-1", "chat-1", nil)
	assert.ErrorIs(t, err, ErrResetAttemptsExhausted)
	assert.False(t, tc.resetCalled, "no reset once the guard has given up")
}

// =========================================================================
// SignalWithRecovery — reset-and-replay of a closed (question/pause-parked) run
// =========================================================================

func TestSignalWithRecovery_LiveWorkflow_SignalsDirectly(t *testing.T) {
	tc := &mockPauseTemporalClient{} // no signalErr → live signal succeeds
	ps := newPauseServiceOver(tc, newMockPauseRepo())

	err := ps.SignalWithRecovery(context.Background(), "wf-1", SignalResume, nil, nil)
	require.NoError(t, err)
	require.Len(t, tc.signalCalls, 1)
	assert.Equal(t, "", tc.signalCalls[0].runID)
	assert.False(t, tc.resetCalled, "a live workflow is signaled directly, never reset")
}

func TestSignalWithRecovery_ClosedFailed_ResetsAndReSignalsOnNewRun(t *testing.T) {
	tc := &mockPauseTemporalClient{
		signalErr:     fmt.Errorf("workflow execution already completed"),
		describeResp:  closedDescribe(enumspb.WORKFLOW_EXECUTION_STATUS_FAILED, "old-run", 11),
		historyEvents: failedByActivityHistory(),
		resetResp:     &workflowservice.ResetWorkflowExecutionResponse{RunId: "new-run"},
	}
	ps := newPauseServiceOver(tc, newMockPauseRepo())
	ps.SetResetGuard(NewResetAttemptGuard(2))

	// A question answer to a dead (Failed) question-parked run: reset-replay, then
	// re-deliver signal.question.<id> on the new run.
	err := ps.SignalWithRecovery(context.Background(), "wf-1", "signal.question.q1", map[string]interface{}{"status": "resolved"}, nil)
	require.NoError(t, err)

	require.True(t, tc.resetCalled, "closed run must be reset-and-replayed")
	require.Len(t, tc.signalCalls, 2, "initial live signal failed, re-signal delivered on the new run")
	assert.Equal(t, "", tc.signalCalls[0].runID)
	assert.Equal(t, "new-run", tc.signalCalls[1].runID)
	assert.Equal(t, "signal.question.q1", tc.signalCalls[1].signalName)
}

// An input update a send carries reaches whichever run wakes, ahead of the
// wake: the live run first, and when that one turns out to be closed, the run
// the reset made — the replay starts from the inputs its history recorded.
func TestSignalWithRecovery_InputUpdateReachesTheRunThatWakes_BeforeTheWake(t *testing.T) {
	tc := &mockPauseTemporalClient{
		signalErr:     fmt.Errorf("workflow execution already completed"),
		describeResp:  closedDescribe(enumspb.WORKFLOW_EXECUTION_STATUS_TERMINATED, "old-run", 11),
		historyEvents: failedByActivityHistory(),
		resetResp:     &workflowservice.ResetWorkflowExecutionResponse{RunId: "new-run"},
	}
	ps := newPauseServiceOver(tc, newMockPauseRepo())
	ps.SetResetGuard(NewResetAttemptGuard(2))

	err := ps.SignalWithRecovery(context.Background(), "wf-1", SignalResume, nil,
		map[string]interface{}{"model": map[string]interface{}{"id": "claude-5.5-opus@anthropic"}})
	require.NoError(t, err)

	require.True(t, tc.resetCalled)
	var toNewRun []string
	for _, call := range tc.signalCalls {
		if call.runID == "new-run" {
			toNewRun = append(toNewRun, call.signalName)
		}
	}
	assert.Equal(t, []string{SignalUpdateWorkflowState, SignalResume}, toNewRun,
		"the new run gets the update, then the resume")
	assert.Equal(t, SignalUpdateWorkflowState, tc.signalCalls[0].signalName,
		"the live attempt sends the update first too; it is what found the run closed")
}

func TestSignalWithRecovery_ClosedFailed_GuardExhausted_FallsBack(t *testing.T) {
	tc := &mockPauseTemporalClient{
		signalErr:     fmt.Errorf("workflow execution already completed"),
		describeResp:  closedDescribe(enumspb.WORKFLOW_EXECUTION_STATUS_FAILED, "old-run", 11),
		historyEvents: failedByActivityHistory(),
		resetResp:     &workflowservice.ResetWorkflowExecutionResponse{RunId: "new-run"},
	}
	ps := newPauseServiceOver(tc, newMockPauseRepo())
	g := NewResetAttemptGuard(1)
	ps.SetResetGuard(g)
	g.Record("wf-1", 11) // pre-exhaust at the same history length

	err := ps.SignalWithRecovery(context.Background(), "wf-1", "signal.question.q1", nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to reset expired workflow",
		"guard-exhausted surfaces the legacy reset error so callers coarse-restart")
	assert.False(t, tc.resetCalled, "no reset once the guard has given up")
}

func TestResumeInterruptedWorkflow_ResetGuardProgress_AllowsAgain(t *testing.T) {
	tc := &mockPauseTemporalClient{
		describeResp:  closedDescribe(enumspb.WORKFLOW_EXECUTION_STATUS_FAILED, "old-run", 400),
		historyEvents: failedByActivityHistory(),
		resetResp:     &workflowservice.ResetWorkflowExecutionResponse{RunId: "new-run"},
	}
	ps := newPauseServiceOver(tc, newMockPauseRepo())
	guard := NewResetAttemptGuard(1)
	ps.SetResetGuard(guard)
	// Prior attempts recorded at a SMALLER history length; the current run made
	// forward progress (400 > 11), so a reset is allowed again.
	guard.Record("wf-1", 11)

	_, err := ps.ResumeInterruptedWorkflow(context.Background(), "wf-1", "chat-1", nil)
	require.NoError(t, err)
	assert.True(t, tc.resetCalled)
	// Ensure the sentinel errors are distinct (defensive).
	assert.False(t, errors.Is(ErrResetAttemptsExhausted, ErrNoReplayableHistory))
}

// A resumed run that waits for its machine is asked to look at it, and only
// once its row reads running: a look that still finds it paused wakes nothing.
func TestResumeWorkflow_AsksForTheMachineAfterTheRowReadsRunning(t *testing.T) {
	for name, tc := range map[string]struct {
		before db.WorkflowStatus
		want   []string
	}{
		"paused":      {before: db.Paused(), want: []string{SignalResume, machinewait.SignalName}},
		"not paused":  {before: db.Failed(), want: []string{SignalResume}},
		"was running": {before: db.Active(), want: []string{SignalResume}},
	} {
		t.Run(name, func(t *testing.T) {
			tc2 := &mockPauseTemporalClient{}
			repo := newMockPauseRepo()
			repo.initialStatus = tc.before
			var sent []string
			tc2.afterSignal = func(signal string) {
				sent = append(sent, signal)
				if signal == machinewait.SignalName {
					assert.Equal(t, db.Active(), repo.status("wf-1"))
				}
			}
			ps := NewPauseService(PauseServiceDeps{Temporal: tc2, Store: repo, Workflows: repo, Updates: repo})
			require.NoError(t, ps.ResumeWorkflow(context.Background(), "wf-1", "chat-1", nil))
			assert.Equal(t, tc.want, sent)
		})
	}
}
