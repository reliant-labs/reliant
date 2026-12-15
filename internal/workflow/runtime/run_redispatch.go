// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"errors"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// A run step dispatched again never runs beside the command it replaces.
//
// A run step whose dispatch ended with no verdict — its machine stopped
// answering mid-command (RunStepOutcomeUnknown), a retry the machine could not
// vouch for (RunStepRetryRefused), a ladder of released attempts or timeouts —
// is dispatched again by whichever path picks it up: a resume, the unattended
// self-resume ladder a minute later, a fresh heartbeat ladder. That is a new
// activity, so its command travels under a new request id
// (types.RunStepRequestID), and the machine, which runs each request id once,
// ran it again while the first copy was still running. On ovh, 2026-12-15, a
// daemon whose gateway stream dropped for longer than the reattach waited
// (load ~115, three drops in twenty minutes) had every PR check that was
// running started a second and a third time: 15 duplicate checks, three
// copies at once in one run directory. Any run step does the same: a deploy, a
// git push, a migration.
//
// So the executor remembers, per node, the request ids of the dispatches that
// ended that way, and hands them to the next dispatch of the same node
// (UnsettledRequestIDsKey). That dispatch first asks the machine about them
// and waits for the command it still runs or holds the result of; it sends the
// command only once the machine has said it has none of them
// (handlers.reattachUnsettled). The ids are derived from the failed activity's
// own id, as the activity derived the id it sent, so nothing new crosses the
// activity boundary to name them, and a worker that predates this ignores the
// input and runs the command as before.
//
// Deterministic by construction: the map changes only on activity
// completions, in the order the history records them, and only an activity's
// input reads it — which replay does not compare.

// noteRunDispatch records how a run step's dispatch ended, for the node's next
// dispatch. activityErr is the activity's own failure (nil on success);
// routed is whether the step's outcome goes on into the graph (a success, or a
// tolerated failure), after which the node's next dispatch is a new run of it,
// not a re-dispatch.
func (e *StepExecutor) noteRunDispatch(running *RunningStep, activityErr error, routed bool) {
	if running == nil || running.ActivityName != runStepActivityName {
		return
	}
	nodeID := running.StepID
	id := ""
	if !routed {
		id = unsettledRunRequestID(e.ctx, activityErr)
	}
	if id == "" {
		delete(e.unsettledRuns, nodeID)
		return
	}
	ids := append([]string{id}, e.unsettledRuns[nodeID]...)
	if len(ids) > types.MaxUnsettledRequestIDs {
		ids = ids[:types.MaxUnsettledRequestIDs]
	}
	if e.unsettledRuns == nil {
		e.unsettledRuns = make(map[string][]string)
	}
	e.unsettledRuns[nodeID] = ids
}

// unsettledRequestIDs is what noteRunDispatch recorded for nodeID: the
// request ids the node's next dispatch must look for first, newest first.
func (e *StepExecutor) unsettledRequestIDs(nodeID string) []string {
	return e.unsettledRuns[nodeID]
}

// runStepActivityName is the activity a run node dispatches.
const runStepActivityName = "ExecuteRunStep"

// unsettledRunRequestID is the request id of the command a failed run-step
// activity may have left running or holding a result: "" when the failure
// proves it never ran (the machine never took it), or when the step was
// stopped — a cancel or a pause stops the command on its machine, and the
// resume after it runs the step afresh, as it always has.
func unsettledRunRequestID(ctx workflow.Context, err error) string {
	var activityErr *temporal.ActivityError
	if err == nil || !errors.As(err, &activityErr) || activityErr.ActivityID() == "" {
		return ""
	}
	var canceled *temporal.CanceledError
	if errors.As(err, &canceled) {
		return ""
	}
	var appErr *temporal.ApplicationError
	if errors.As(err, &appErr) {
		switch appErr.Type() {
		case types.RunStepMachineUnavailableErrType, "RunStepNotDispatched":
			return ""
		}
	}
	execution := workflow.GetInfo(ctx).WorkflowExecution
	return types.RunStepRequestID(execution.ID, execution.RunID, activityErr.ActivityID())
}
