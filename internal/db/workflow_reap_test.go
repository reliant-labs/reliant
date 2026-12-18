// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"
	"reflect"
	"testing"

	"github.com/reliant-labs/reliant/internal/store"
)

// TestReapOrphanedWorkflowDescendants is the invariant
// CascadeTerminalStatusToDescendants asserts, read from the other direction: a
// workflow whose parent is terminal is not running.
//
// The regression it pins: `reliant workflow cancel` hard-terminates the
// Temporal execution, so the workflow's completion handler — the only thing
// that drives the cascade on a cancel — never runs.
// The root row was repaired by hand; every spawn and thread row underneath it
// was left at running (2) / paused (6) forever, because nothing revisits a row
// with a parent_id and `workflow ps` filters on status alone. Forty such rows
// were still being reported as live runs an hour after the cancel.
func TestReapOrphanedWorkflowDescendants(t *testing.T) {
	t.Parallel()

	repo, cleanup := SetupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	chatID := "chat-reap"
	createActivityTestChat(t, repo, chatID)

	// Cancelled root with a whole live subtree under it — the shape a user
	// cancel leaves behind.
	cancelledRoot := "wf-cancelled-root"
	cancelledChild := "wf-cancelled-child"
	cancelledGrandchild := "wf-cancelled-grandchild"
	insertTestWorkflowWithParent(t, repo, cancelledRoot, chatID, nil, Cancelled())
	insertTestWorkflowWithParent(t, repo, cancelledChild, chatID, &cancelledRoot, Active())
	insertTestWorkflowWithParent(t, repo, cancelledGrandchild, chatID, &cancelledChild, Paused())

	// Failed root — the reconciler's own terminate paths leave the identical
	// shape, so the repair must not be cancel-specific.
	failedRoot := "wf-failed-root"
	failedChild := "wf-failed-child"
	insertTestWorkflowWithParent(t, repo, failedRoot, chatID, nil, Failed())
	insertTestWorkflowWithParent(t, repo, failedChild, chatID, &failedRoot, Active())

	// A LIVE root and its live child. Reaping these would kill running work,
	// which is a far worse failure than the one being fixed.
	liveRoot := "wf-live-root"
	liveChild := "wf-live-child"
	insertTestWorkflowWithParent(t, repo, liveRoot, chatID, nil, Active())
	insertTestWorkflowWithParent(t, repo, liveChild, chatID, &liveRoot, Active())

	// A paused root and its paused child: a pause is resumable, not terminal.
	pausedRoot := "wf-paused-root"
	pausedChild := "wf-paused-child"
	insertTestWorkflowWithParent(t, repo, pausedRoot, chatID, nil, Paused())
	insertTestWorkflowWithParent(t, repo, pausedChild, chatID, &pausedRoot, Active())

	// An already-completed descendant of a terminal root must not be counted
	// or rewritten — the count is what the reconciler reports as anomalies.
	settledChild := "wf-settled-child"
	insertTestWorkflowWithParent(t, repo, settledChild, chatID, &cancelledRoot, Completed())

	reaped, err := statusWrites(repo).ReapOrphanedWorkflowDescendants(ctx)
	if err != nil {
		t.Fatalf("ReapOrphanedWorkflowDescendants: %v", err)
	}
	gotReaped := map[string]ReapedWorkflow{}
	for _, row := range reaped {
		gotReaped[row.WorkflowID] = row
	}
	wantReaped := map[string]ReapedWorkflow{
		cancelledChild:      {WorkflowID: cancelledChild, ChatID: chatID, StopReason: StopReasonCancelled},
		cancelledGrandchild: {WorkflowID: cancelledGrandchild, ChatID: chatID, StopReason: StopReasonCancelled},
		failedChild:         {WorkflowID: failedChild, ChatID: chatID, StopReason: StopReasonFailed},
	}
	if len(reaped) != len(wantReaped) || !reflect.DeepEqual(gotReaped, wantReaped) {
		t.Errorf("reaped %+v, want exactly %+v (two under the cancelled root, one under the failed root) — "+
			"each row with its chat and the stop reason it took, which is what the reconciler reports", reaped, wantReaped)
	}

	assertStatus := func(id string, want WorkflowStatus, why string) {
		t.Helper()
		wf, err := store.LoadWorkflow(ctx, repo.ORM(), id)
		if err != nil {
			t.Fatalf("GetWorkflow(%s): %v", id, err)
		}
		if wf.Status != want {
			t.Errorf("%s: status %d, want %d — %s", id, wf.Status, want, why)
		}
	}

	// Reaped rows take the same status the direct cascade writes, so a row
	// repaired here is indistinguishable from one cascaded on the write path —
	// including the distinction between a run that finished and one that was
	// terminated. A reap that wrote COMPLETED here would re-introduce, one poll
	// later, exactly the laundering the cascade was fixed to stop.
	assertStatus(cancelledChild, Cancelled(), "a child of a cancelled root was cancelled, not completed")
	assertStatus(cancelledGrandchild, Cancelled(), "the reap is recursive: a grandchild is stranded exactly as hard as a child, and inherits the same terminal status")
	assertStatus(failedChild, Failed(), "the leak is not cancel-specific — every terminate path has it, and each keeps its own status")

	// Terminal parents themselves are never rewritten: this repairs
	// descendants only, and a cancelled run must stay distinguishable from a
	// completed one (it is what routes the next message to a fresh start).
	assertStatus(cancelledRoot, Cancelled(), "the reap must not rewrite the parent it read")
	assertStatus(failedRoot, Failed(), "the reap must not rewrite the parent it read")

	assertStatus(liveRoot, Active(), "a root is never reaped by this repair")
	assertStatus(liveChild, Active(), "a live parent's child is live work — reaping it would kill a running run")
	assertStatus(pausedRoot, Paused(), "paused is resumable, not terminal")
	assertStatus(pausedChild, Active(), "a paused parent has not ended, so its child has not either")

	// Idempotent: a second pass over a repaired tree finds nothing, so the
	// reconciler does not report the same anomaly on every 30s poll.
	again, err := statusWrites(repo).ReapOrphanedWorkflowDescendants(ctx)
	if err != nil {
		t.Fatalf("ReapOrphanedWorkflowDescendants (second pass): %v", err)
	}
	if len(again) != 0 {
		t.Errorf("second pass reaped %+v, want none — the repair must converge", again)
	}
}
