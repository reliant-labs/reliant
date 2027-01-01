// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"errors"
	"fmt"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/workflow/core"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// An action step that is started again is still the same write.
//
// A pause, an interrupt, a run of failed heartbeats or a used-up retry ladder
// ends a step's dispatch, and the step is dispatched again as a new activity.
// Nothing of an activity tells the next one that its request may already be
// out, so the workflow names the write and hands the name to every dispatch of
// it; the write ledger looks up what the earlier ones sent (writeledger's
// cutoff.go).
//
// Deterministic by construction, as a run step's command id is
// (run_redispatch.go): the name comes from a counter that changes only at
// dispatches, and only an activity's input carries it, which replay does not
// compare. No event is recorded for it, so it needs no version gate and an
// older worker replays the run.
//
// A continue-as-new starts the names over with its run id, and no action step
// is started again across one. The successor enters the loop that handed off,
// which does so between iterations, or the workflow's own resume_node, which is
// a new step then. Its sub-agents can be carried over in the middle of an
// iteration, but have no action steps (TestAgentWorkflowHasNoActionStep).

// stepWrite is the write of one action step, across its dispatches.
type stepWrite struct {
	id string
	// dispatch counts them, from 1.
	dispatch int32
	// startedAt is when the first one was made.
	startedAt time.Time
}

// startAgain dispatches again a step whose dispatch ended with failure, as the
// same write. Only a step that failed because its write may be out gets a new
// one: its failure said that going on sends again, and somebody went on.
func (e *StepExecutor) startAgain(running *RunningStep, failure error) *RunningStep {
	write := running.write
	if saidWriteMayBeOut(failure) {
		write = nil
	}
	return e.start(&core.TriggeredNode{Node: running.Node, Event: running.Event}, write)
}

// saidWriteMayBeOut reports whether failure is, anywhere on its chain, the one
// that asks a person whether to send again (types.WriteCutOffErrType).
func saidWriteMayBeOut(failure error) bool {
	var app *temporal.ApplicationError
	for errors.As(failure, &app) {
		if app.Type() == types.WriteCutOffErrType {
			return true
		}
		failure = errors.Unwrap(app)
	}
	return false
}

// nextWrite is the write of the step about to be dispatched: the repeated one,
// one dispatch on, else a new one. nil for a step that is not an action.
func (e *StepExecutor) nextWrite(node *reliantv1.Node, repeated *stepWrite) *stepWrite {
	if node.GetType() != model.NodeTypeAction || e.childTracker == nil {
		return nil
	}
	if repeated != nil {
		return &stepWrite{id: repeated.id, dispatch: repeated.dispatch + 1, startedAt: repeated.startedAt}
	}
	e.childTracker.actionWrites++
	return &stepWrite{
		id:        fmt.Sprintf("%s/write-%d", workflow.GetInfo(e.ctx).WorkflowExecution.RunID, e.childTracker.actionWrites),
		dispatch:  1,
		startedAt: workflow.Now(e.ctx),
	}
}

// stamp puts the write on the step's runtime context. A nil write leaves it as
// it was.
func (w *stepWrite) stamp(rtx *types.RuntimeContext) {
	if w == nil {
		return
	}
	rtx.WriteID, rtx.WriteDispatch, rtx.WriteStartedAt = w.id, w.dispatch, w.startedAt
}
