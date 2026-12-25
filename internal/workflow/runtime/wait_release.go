// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	types "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// A WAITING TOOL CALL MUST NOT HOLD A CONTINUE-AS-NEW HANDOFF.
//
// A handoff waits until every background spawn has parked at an iteration
// boundary and the top-level loop is at one of its own (continue_as_new.go). A
// parked spawn does no work until the handoff is taken. So one thread inside
// shell_wait or spawn_status(wait) held every other one idle until the wait's
// budget ran out, up to twenty minutes; and a root that waited on a parked
// spawn waited for something that could not finish before the handoff.
//
// So once nothing but a waiting batch holds the handoff, the workflow releases
// that batch's waits: it records the batch's key on the thread
// (ReleaseThreadWaits), and the running execute_tools activity, which already
// polls for reasons to end a preemptable call early (mail), reads it and ends
// them with a successful result saying why. Nothing else in the batch is
// touched.
//
// Why a durable mark: the activity may be on another pod, and may not have
// started when the release is made, so a fire-and-forget message could miss it
// and the wait would run its whole budget. An activity cancellation already
// means the user stopped the call, and a query from the activity would replay
// the history on a cold worker.
//
// Only a batch whose end leads straight to such a boundary is released: one of
// a spawn's own agent loop, or of a top-level loop. A nested loop takes
// another turn after its batch with no boundary between, so releasing its wait
// would only make it wait again, and again.

// releaseWaitsChangeID gates the release, asked once per observation and keyed
// by the history length it was observed at (replay-stable), like
// askUserParksChangeID: a history recorded before the release existed answers
// DefaultVersion at every observation it replays and keeps waiting, and a run
// already held by a wait releases it at its next live workflow task.
const releaseWaitsChangeID = "release-waits-for-handoff"

// ReleaseThreadWaitsActivityName is the local activity that records the
// release (handlers.ReleaseThreadWaitsActivity).
const ReleaseThreadWaitsActivityName = "ReleaseThreadWaits"

// spawnWaitsDue reports whether a background spawn's waits must end: a handoff
// is requested and can be taken, so the spawn should reach its boundary and
// park. An armed pause blocks the handoff, so it releases nothing.
func (t *ChildWorkflowTracker) spawnWaitsDue() bool {
	return t.handoffCapable > 0 && t.handoffRequested && (t.pauseArmed == nil || !t.pauseArmed())
}

// rootWaitsDue reports whether the top-level loop's waits must end: it is all
// that holds the handoff, every live spawn having parked (past the hard
// threshold the handoff waits for none). Never earlier, because the top-level
// loop does not park: cut while a spawn is still busy, it would take a paid
// turn, wait again and be cut again. Once due, the boundary after the batch
// hands off, so it is cut once. Short of the hard threshold, with no live
// spawn nobody is idle, so its wait runs on rather than cost a turn.
func (t *ChildWorkflowTracker) rootWaitsDue() bool {
	if !t.spawnWaitsDue() {
		return false
	}
	return t.handoffHard || (len(t.liveDetachedSpawns) > 0 && t.allLiveSpawnsParked())
}

type waitReleaseDueKey struct{}

// withWaitReleaseDue attaches when an execute_tools batch's waits must end;
// nil: never.
func withWaitReleaseDue(ctx workflow.Context, due func() bool) workflow.Context {
	return workflow.WithValue(ctx, waitReleaseDueKey{}, due)
}

// releaseBatchWaits watches the regular tool batch of calls, running as batch,
// and releases its waits once due. It issues no command until then.
func releaseBatchWaits(ctx workflow.Context, rtx types.RuntimeContext, calls []*reliantv1.ToolCallMsg, batch workflow.Future) {
	due, _ := ctx.Value(waitReleaseDueKey{}).(func() bool)
	if due == nil {
		return
	}
	firstWait := ""
	for _, call := range calls {
		if types.IsWaitTool(call.GetName()) {
			firstWait = call.GetId()
			break
		}
	}
	if firstWait == "" {
		return
	}
	workflow.Go(ctx, func(gCtx workflow.Context) {
		observed := -1
		for {
			var length int
			if err := workflow.Await(gCtx, func() bool {
				length = workflow.GetInfo(gCtx).GetCurrentHistoryLength()
				return batch.IsReady() || (due() && length != observed)
			}); err != nil {
				return
			}
			// Await tests its predicate before cancellation, so look again.
			if gCtx.Err() != nil || batch.IsReady() {
				return
			}
			changeID := fmt.Sprintf("%s/%s/%d/%s/%d", releaseWaitsChangeID, rtx.StepID, rtx.LoopIteration, firstWait, length)
			if workflow.GetVersion(gCtx, changeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
				// Recorded before the release existed: that run kept waiting.
				observed = length
				continue
			}
			localCtx := workflow.WithLocalActivityOptions(gCtx, workflow.LocalActivityOptions{
				ScheduleToCloseTimeout: 30 * time.Second,
				StartToCloseTimeout:    5 * time.Second,
				RetryPolicy: &temporal.RetryPolicy{
					InitialInterval:    200 * time.Millisecond,
					BackoffCoefficient: 2.0,
					MaximumInterval:    2 * time.Second,
					MaximumAttempts:    3,
				},
			})
			input := types.ReleaseThreadWaitsInput{
				ChatID: rtx.ChatID,
				Thread: rtx.Thread,
				Key:    types.WaitReleaseKey(workflow.GetInfo(gCtx).WorkflowExecution.RunID, rtx.StepID, rtx.LoopIteration, firstWait),
			}
			workflow.GetLogger(gCtx).Info("[WaitRelease] Ending a tool batch's waits for the continue-as-new handoff",
				"thread", rtx.Thread, "stepID", rtx.StepID, "iteration", rtx.LoopIteration, "toolCallID", firstWait)
			if err := workflow.ExecuteLocalActivity(localCtx, ReleaseThreadWaitsActivityName, input).Get(gCtx, nil); err != nil {
				// The waits run out their own budget, as they did before.
				workflow.GetLogger(gCtx).Warn("[WaitRelease] Failed to release the batch's waits",
					"thread", rtx.Thread, "toolCallID", firstWait, "error", err)
			}
			return
		}
	})
}
