// Copyright (c) 2025 Reliant Labs. All rights reserved.
package reconciliation

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/api/enums/v1"
	failurepb "go.temporal.io/api/failure/v1"
	historypb "go.temporal.io/api/history/v1"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
)

// A hard Temporal TERMINATE is the one closure a workflow can never report:
// the worker receives no further workflow task, so the completion handler,
// the status activity and the error activity all never run. Before this
// suite existed the reconciler repaired the DB status in silence and the UI
// went on showing dead agents as running
// (dev-docs/incidents/2026-08-12-spawn-history-cap.md).

// CreateChatUpdate on the shared mockRepo records only tool-call status
// updates (db.EmitToolCallUpdate's, for the backgrounded-process tests) and
// drops the rest. Any test whose workflow drifts to a terminal failed status
// now reaches the emit path, and mockRepo's embedded ReconcilerStore is a nil
// interface, so every method the pass calls must exist here or it panics.
// Tests that care about the emitted error use terminationRepo below, which
// records instead.
func (m *mockRepo) CreateChatUpdate(_ context.Context, _ string, updateType reliantv1.ChatUpdateType, _ string, data string) error {
	if updateType != db.UpdateTypeToolCall {
		return nil
	}
	var update db.ToolCallUpdate
	if err := json.Unmarshal([]byte(data), &update); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.emittedToolCallUpdates = append(m.emittedToolCallUpdates, update)
	return nil
}

// terminationRepo records the chat_updates rows the reconciler writes, and
// models CompareAndSwapWorkflowStatus with REAL CAS semantics so a
// multi-pass test behaves like the live reconcile loop: the pass that wins
// the transition is the only one that sees a mismatch.
//
// It embeds *mockRepo rather than extending it so the shared mock in
// reconciler_test.go stays untouched.
type terminationRepo struct {
	*mockRepo

	mu          sync.Mutex
	rows        map[string]*db.Workflow // workflowID -> current row (status is live)
	chatUpdates []recordedChatUpdate
}

type recordedChatUpdate struct {
	chatID     string
	updateType reliantv1.ChatUpdateType
	entityID   string
	data       map[string]any
}

func newTerminationRepo(workflows ...*db.Workflow) *terminationRepo {
	r := &terminationRepo{
		mockRepo: newMockRepo(),
		rows:     make(map[string]*db.Workflow, len(workflows)),
	}
	for _, wf := range workflows {
		r.rows[wf.ID] = wf
	}
	return r
}

func (r *terminationRepo) ListWorkflowsByStatus(_ context.Context, status db.WorkflowStatus) ([]*db.Workflow, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*db.Workflow
	for _, wf := range r.rows {
		if wf.Status == status {
			out = append(out, wf)
		}
	}
	return out, nil
}

// CompareAndSwapWorkflowStatus swaps only when the row still holds the
// expected status — the property the whole idempotency guarantee rests on.
func (r *terminationRepo) CompareAndSwapWorkflowStatus(_ context.Context, id string, newStatus, expectedStatus db.WorkflowStatus) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	wf, ok := r.rows[id]
	if !ok || wf.Status != expectedStatus {
		return false, nil
	}
	wf.Status = newStatus
	return true, nil
}

func (r *terminationRepo) CreateChatUpdate(_ context.Context, chatID string, updateType reliantv1.ChatUpdateType, entityID string, data string) error {
	var parsed map[string]any
	if err := json.Unmarshal([]byte(data), &parsed); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.chatUpdates = append(r.chatUpdates, recordedChatUpdate{
		chatID:     chatID,
		updateType: updateType,
		entityID:   entityID,
		data:       parsed,
	})
	return nil
}

func (r *terminationRepo) errorUpdates() []recordedChatUpdate {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []recordedChatUpdate
	for _, u := range r.chatUpdates {
		if u.updateType == db.UpdateTypeError {
			out = append(out, u)
		}
	}
	return out
}

// makeTerminatedDescribeResp is makeTerminalDescribeResp's TERMINATED
// variant, kept separate because only this status carries a reason event.
func makeTerminatedDescribeResp(runID string) *workflowservice.DescribeWorkflowExecutionResponse {
	return &workflowservice.DescribeWorkflowExecutionResponse{
		WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{
			Status:        enums.WORKFLOW_EXECUTION_STATUS_TERMINATED,
			Execution:     &commonpb.WorkflowExecution{RunId: runID},
			HistoryLength: 51199,
		},
	}
}

// makeTerminatedCloseEvent is the close event Temporal wrote for the
// incident this path exists for, reason and all.
func makeTerminatedCloseEvent(reason string) []*historypb.HistoryEvent {
	return []*historypb.HistoryEvent{
		{
			EventId:   51199,
			EventType: enums.EVENT_TYPE_WORKFLOW_EXECUTION_TERMINATED,
			Attributes: &historypb.HistoryEvent_WorkflowExecutionTerminatedEventAttributes{
				WorkflowExecutionTerminatedEventAttributes: &historypb.WorkflowExecutionTerminatedEventAttributes{
					Reason:   reason,
					Identity: "history-service",
				},
			},
		},
	}
}

func terminatedChatWorkflow() *db.Workflow {
	return &db.Workflow{
		ID:           "wf-1",
		ChatID:       "chat-1",
		Thread:       "thread-main",
		Status:       db.Active(),
		WorkflowName: "builtin://agent",
	}
}

func TestReconciler_HardTermination_EmitsUserVisibleError(t *testing.T) {
	repo := newTerminationRepo(terminatedChatWorkflow())
	tempClient := &mockReconcilerTemporalClient{
		describeResponses: map[string]mockDescribeResponse{
			"wf-1": {resp: makeTerminatedDescribeResp("run-1")},
		},
		historyEvents: makeTerminatedCloseEvent("Workflow history count exceeds limit."),
	}

	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: tempClient, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})

	_, errs := reconciler.ReconcileRunningWorkflows(context.Background())
	require.Empty(t, errs)

	// The DB status is repaired to Failed, which is what keeps the position
	// checkpoint and routes the next message into resume-at-position.
	assert.Equal(t, db.Failed(), repo.rows["wf-1"].Status)

	// ...and, unlike before, the user is told.
	updates := repo.errorUpdates()
	require.Len(t, updates, 1, "a terminated run must emit exactly one error to the user")

	update := updates[0]
	assert.Equal(t, "chat-1", update.chatID)

	data := update.data
	assert.Equal(t, "error", data["update_type"], "must match the frontend ErrorUpdate shape")
	assert.Equal(t, "chat-1", data["chat_id"])
	assert.Equal(t, "wf-1", data["workflow_id"])
	assert.Equal(t, silentTerminationErrorType, data["activity_type"])
	assert.NotEmpty(t, data["timestamp"])
	assert.Equal(t, update.entityID, data["id"], "entity id and payload id must agree")

	// Scoped to the THREAD, not the chat: a chat-scoped error renders inside
	// every thread of the chat, including spawns that had nothing to do with
	// it (see WorkflowErrorInput.Thread).
	assert.Equal(t, "thread-main", data["thread"])

	// Temporal's reason is for operators, not the chat.
	assert.NotContains(t, data["error_message"], "Workflow history count")

	// The summary is what the timeline shows collapsed, so it carries the
	// three facts that matter: it stopped, it was not the user's doing, and
	// it resumes.
	summary, _ := data["error_summary"].(string)
	assert.Equal(t, silentTerminationSummary, summary)
	assert.Contains(t, summary, "Send a message to continue")
}

func TestReconciler_HardTermination_ErrorEmittedOncePerRun(t *testing.T) {
	// The loop runs every ~30s and would otherwise re-emit forever. The CAS
	// is the guard: only the pass that wins the transition out of running
	// sees a mismatch at all.
	repo := newTerminationRepo(terminatedChatWorkflow())
	tempClient := &mockReconcilerTemporalClient{
		describeResponses: map[string]mockDescribeResponse{
			"wf-1": {resp: makeTerminatedDescribeResp("run-1")},
		},
		historyEvents: makeTerminatedCloseEvent("Workflow history count exceeds limit."),
	}

	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: tempClient, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})

	for pass := 1; pass <= 2; pass++ {
		_, errs := reconciler.ReconcileRunningWorkflows(context.Background())
		require.Empty(t, errs, "pass %d", pass)
	}

	assert.Len(t, repo.errorUpdates(), 1,
		"two reconcile passes over the same dead run must emit exactly one error")
}

func TestReconciler_HardTermination_WhilePaused_EmitsError(t *testing.T) {
	// A run parked on a pause that dies is if anything MORE surprising: the
	// user was waiting on a resume that will never come.
	wf := terminatedChatWorkflow()
	wf.Status = db.Paused()
	repo := newTerminationRepo(wf)
	tempClient := &mockReconcilerTemporalClient{
		describeResponses: map[string]mockDescribeResponse{
			"wf-1": {resp: makeTerminatedDescribeResp("run-1")},
		},
		historyEvents: makeTerminatedCloseEvent("Workflow history count exceeds limit."),
	}

	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: tempClient, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})

	_, errs := reconciler.ReconcileRunningWorkflows(context.Background())
	require.Empty(t, errs)

	assert.Equal(t, db.Failed(), repo.rows["wf-1"].Status)
	require.Len(t, repo.errorUpdates(), 1, "a paused run that was terminated must also notify")
}

func TestReconciler_HardTermination_ReasonUnavailable_StillEmits(t *testing.T) {
	// Reading the close event is best-effort enrichment. Losing the reason
	// must never cost the user the notification itself.
	repo := newTerminationRepo(terminatedChatWorkflow())
	tempClient := &mockReconcilerTemporalClient{
		describeResponses: map[string]mockDescribeResponse{
			"wf-1": {resp: makeTerminatedDescribeResp("run-1")},
		},
		historyEvents: nil, // no close event available
	}

	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: tempClient, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})

	_, errs := reconciler.ReconcileRunningWorkflows(context.Background())
	require.Empty(t, errs)

	updates := repo.errorUpdates()
	require.Len(t, updates, 1)
	assert.Equal(t, silentTerminationSummary, updates[0].data["error_message"])
	assert.NotContains(t, updates[0].data["error_message"], "Cause:",
		"no reason available means no empty Cause clause")
}

func TestReconciler_CleanCompletionDrift_EmitsNoError(t *testing.T) {
	// A run that merely finished before its status activity landed is not a
	// failure, and telling the user their chat broke would be a lie.
	repo := newTerminationRepo(terminatedChatWorkflow())
	tempClient := &mockReconcilerTemporalClient{
		describeResponses: map[string]mockDescribeResponse{
			"wf-1": {resp: makeTerminalDescribeResp(enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)},
		},
	}

	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: tempClient, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})

	_, errs := reconciler.ReconcileRunningWorkflows(context.Background())
	require.Empty(t, errs)

	assert.Equal(t, db.Completed(), repo.rows["wf-1"].Status)
	assert.Empty(t, repo.errorUpdates(), "a completed run must not report an error")
}

func TestReconciler_UserCancelledDrift_EmitsNoError(t *testing.T) {
	// The user asked for this one. Reporting it back to them as a system
	// failure is noise.
	repo := newTerminationRepo(terminatedChatWorkflow())
	tempClient := &mockReconcilerTemporalClient{
		describeResponses: map[string]mockDescribeResponse{
			"wf-1": {resp: makeTerminalDescribeResp(enums.WORKFLOW_EXECUTION_STATUS_CANCELED)},
		},
	}

	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: tempClient, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})

	_, errs := reconciler.ReconcileRunningWorkflows(context.Background())
	require.Empty(t, errs)

	assert.Equal(t, db.Cancelled(), repo.rows["wf-1"].Status)
	assert.Empty(t, repo.errorUpdates(), "a user cancel must not report an error")
}

// makeReplayedFailureCloseEvent is the close event of a run that a
// mis-targeted reset-and-replay closed in milliseconds: the Go SDK's chain
// for `fmt.Errorf("preflight daemon check failed: %w", activityErr)`.
func makeReplayedFailureCloseEvent() []*historypb.HistoryEvent {
	return []*historypb.HistoryEvent{
		{
			EventId:   39,
			EventType: enums.EVENT_TYPE_WORKFLOW_EXECUTION_FAILED,
			Attributes: &historypb.HistoryEvent_WorkflowExecutionFailedEventAttributes{
				WorkflowExecutionFailedEventAttributes: &historypb.WorkflowExecutionFailedEventAttributes{
					Failure: &failurepb.Failure{
						Message: "preflight daemon check failed: activity error (type: PreflightDaemonCheck, scheduledEventID: 11, startedEventID: 12): this workflow requires a daemon but none is available",
						FailureInfo: &failurepb.Failure_ApplicationFailureInfo{
							ApplicationFailureInfo: &failurepb.ApplicationFailureInfo{Type: "wrapError"},
						},
						Cause: &failurepb.Failure{
							Message: "activity error",
							FailureInfo: &failurepb.Failure_ActivityFailureInfo{
								ActivityFailureInfo: &failurepb.ActivityFailureInfo{
									ScheduledEventId: 11,
									StartedEventId:   12,
									ActivityType:     &commonpb.ActivityType{Name: "PreflightDaemonCheck"},
								},
							},
							Cause: &failurepb.Failure{
								Message: "this workflow requires a daemon but none is available. Start one locally with 'reliant daemon start' or deploy a cloud daemon",
								FailureInfo: &failurepb.Failure_ApplicationFailureInfo{
									ApplicationFailureInfo: &failurepb.ApplicationFailureInfo{},
								},
							},
						},
					},
				},
			},
		},
	}
}

func TestReconciler_ReplayedFailureDrift_SurfacesRootCause(t *testing.T) {
	// A FAILED close that the workflow never reported (its WorkflowError
	// activity was already in replayed history) must reach the user with the
	// chain's root cause, not the bare "stopped by the system".
	repo := newTerminationRepo(terminatedChatWorkflow())
	tempClient := &mockReconcilerTemporalClient{
		describeResponses: map[string]mockDescribeResponse{
			"wf-1": {resp: makeTerminalDescribeResp(enums.WORKFLOW_EXECUTION_STATUS_FAILED)},
		},
		historyEvents: makeReplayedFailureCloseEvent(),
	}

	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: tempClient, Config: DefaultConfig(), Mailbox: repo, Orphans: repo})

	_, errs := reconciler.ReconcileRunningWorkflows(context.Background())
	require.Empty(t, errs)

	assert.Equal(t, db.Failed(), repo.rows["wf-1"].Status)
	updates := repo.errorUpdates()
	require.Len(t, updates, 1)
	msg, _ := updates[0].data["error_message"].(string)
	assert.Contains(t, msg, silentTerminationSummary)
	assert.Contains(t, msg, "Cause: this workflow requires a daemon but none is available",
		"the innermost message of the chain is the actionable one")
	assert.NotContains(t, msg, "scheduledEventID", "SDK wrapper text must not leak to the user")
}

func TestRootCauseMessage(t *testing.T) {
	assert.Equal(t, "", rootCauseMessage(nil))
	assert.Equal(t, "outer", rootCauseMessage(&failurepb.Failure{Message: "outer", Cause: &failurepb.Failure{}}),
		"an empty innermost message must not erase the outer one")
	assert.Equal(t, "root", rootCauseMessage(&failurepb.Failure{Message: "outer", Cause: &failurepb.Failure{Message: "root"}}))
}
