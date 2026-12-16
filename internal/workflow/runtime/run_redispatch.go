// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"errors"
	"fmt"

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
// activity, so its command travels under a new request id, and the machine,
// which runs each request id once, ran it again while the first copy was
// still running. On ovh, 2026-12-15, a daemon whose gateway stream dropped for
// longer than the reattach waited (load ~115, three drops in twenty minutes)
// had every PR check that was running started a second and a third time: 15
// duplicate checks, three copies at once in one run directory. Any run step
// does the same: a deploy, a git push, a migration.
//
// So the executor keeps, per node, the request ids of every dispatch that
// ended without a verdict, and hands them all to the node's next dispatch:
//
//   - unsettled: dispatches that ended with no verdict. The next dispatch
//     reattaches to the command its machine still runs or holds the result
//     of, and sends its own only once the machine has none of them
//     (handlers.reattachUnsettled).
//   - stopped: dispatches a cancel or pause ended. Each was told to stop
//     every command it knew of, but a stop is a fire-and-forget push nothing
//     confirms, so the next dispatch stops them again and waits for each to
//     end before it runs the step afresh (handlers.settleStopped), as a resume
//     after a pause always has.
//
// No id is dropped until the node gets a verdict: only the machine can say a
// command is gone, and the activity that asks it cannot tell the workflow, so
// an id whose command a later dispatch merely reattached to stays as long as
// the ones after it. One status question per id is the whole cost.
//
// Each dispatch's activity id is assigned before scheduling, and its command
// id is derived from it with types.RunStepRequestID, just as older activity
// workers derive it. Thus the workflow knows the command id even on cancel,
// and retries on a different worker version still find the same command.
// Replay retains the previous identity schemes for recorded histories.
//
// Deterministic by construction: the counter and the lists change only at
// dispatches and completions, in the order the history records them, and only
// an activity's input reads them — which replay does not compare.

// runStepDispatchIDChangeID gates minting each run step's command id in the
// workflow. Before it the activity derived it from its activity id.
const runStepDispatchIDChangeID = "run-step-dispatch-id"

// runStepActivityName is the activity a run node dispatches.
const runStepActivityName = "ExecuteRunStep"

// runDispatchLists are one node's earlier dispatches whose commands may still
// run, newest first.
type runDispatchLists struct {
	unsettled []string
	stopped   []string
}

// nextRunRequestID returns the command id and the explicit activity id that
// makes even older handlers send under it. Older histories retain their ids.
func (e *StepExecutor) nextRunRequestID() (string, string) {
	if e.childTracker == nil {
		return "", ""
	}
	version := workflow.GetVersion(e.ctx, runStepDispatchIDChangeID, workflow.DefaultVersion, 2)
	if version == workflow.DefaultVersion {
		return "", ""
	}
	e.childTracker.runStepDispatches++
	execution := workflow.GetInfo(e.ctx).WorkflowExecution
	if version == 1 {
		return types.RunStepDispatchRequestID(execution.ID, execution.RunID, e.childTracker.runStepDispatches), ""
	}
	activityID := fmt.Sprintf("run-step-dispatch-%d", e.childTracker.runStepDispatches)
	return types.RunStepRequestID(execution.ID, execution.RunID, activityID), activityID
}

// runDispatchInputs sets on a run step's input the id its command goes under
// and the node's earlier dispatches to settle first.
func (e *StepExecutor) runDispatchInputs(nodeID string, runInputs map[string]interface{}) (string, string) {
	for _, key := range []string{types.RunRequestIDKey, types.UnsettledRequestIDsKey, types.StoppedRequestIDsKey} {
		delete(runInputs, key)
	}
	requestID, activityID := e.nextRunRequestID()
	if requestID != "" {
		runInputs[types.RunRequestIDKey] = requestID
	}
	lists := e.unsettledRuns[nodeID]
	if len(lists.unsettled) > 0 {
		runInputs[types.UnsettledRequestIDsKey] = append([]string(nil), lists.unsettled...)
	}
	if len(lists.stopped) > 0 {
		runInputs[types.StoppedRequestIDsKey] = append([]string(nil), lists.stopped...)
	}
	return requestID, activityID
}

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
	if routed || activityErr == nil {
		delete(e.unsettledRuns, nodeID)
		return
	}
	own := running.RunRequestID
	if own == "" {
		own = activityRequestID(e.ctx, activityErr)
	}
	lists := e.unsettledRuns[nodeID]
	switch {
	case isCanceled(activityErr):
		// Told to stop, unconfirmed: every command the dispatch knew of.
		lists = runDispatchLists{stopped: prependUnique(own, append(append([]string(nil), lists.unsettled...), lists.stopped...))}
	case neverDispatched(activityErr):
		// Its own command never reached the machine; the earlier ones are
		// as unsettled as they were.
	default:
		lists.unsettled = prependUnique(own, lists.unsettled)
	}
	if len(lists.unsettled) == 0 && len(lists.stopped) == 0 {
		delete(e.unsettledRuns, nodeID)
		return
	}
	if e.unsettledRuns == nil {
		e.unsettledRuns = make(map[string]runDispatchLists)
	}
	e.unsettledRuns[nodeID] = lists
}

// prependUnique is id followed by ids, without repeats ("" dropped).
func prependUnique(id string, ids []string) []string {
	out := make([]string, 0, len(ids)+1)
	seen := map[string]bool{"": true}
	for _, v := range append([]string{id}, ids...) {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func isCanceled(err error) bool {
	var canceled *temporal.CanceledError
	return errors.As(err, &canceled)
}

// neverDispatched reports a failure that proves the dispatch's own command
// never reached a machine.
func neverDispatched(err error) bool {
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) {
		return false
	}
	switch appErr.Type() {
	case types.RunStepMachineUnavailableErrType, "RunStepNotDispatched":
		return true
	}
	return false
}

// activityRequestID is the id a dispatch the workflow did not name sent its
// command under: its activity's (types.RunStepRequestID), as a failure's
// ActivityError names it. "" when the failure does not name one.
func activityRequestID(ctx workflow.Context, err error) string {
	var activityErr *temporal.ActivityError
	if !errors.As(err, &activityErr) || activityErr.ActivityID() == "" {
		return ""
	}
	execution := workflow.GetInfo(ctx).WorkflowExecution
	return types.RunStepRequestID(execution.ID, execution.RunID, activityErr.ActivityID())
}
