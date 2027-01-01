// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"errors"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// resumeInPlaceChangeID gates resuming a router, and an iteration of a parallel
// loop, where a pause cut it off.
//
// Before it, both returned the cancellation. A router's ended the sub-workflow
// around it, which the resume then ran again from its first step. An
// iteration's ended a fail_fast loop, which ran all its iterations again, and
// counted as a failure under the other policies, so that the resume went on
// without it.
//
// Histories recorded before it replay so. A run that took the old path once
// keeps to it until it ends or continues as new: a version is fixed per run.
const resumeInPlaceChangeID = "resume-router-and-parallel-in-place"

// resumedInPlace is asked when err ended something of this thread's. For a
// pause it blocks until the resume and returns true: run it again. end is what
// to end with instead when the run or the thread was cancelled, or when the
// parallel loop around this has returned without waiting for it: nobody would
// see what it does, but its writes would go out. Both are zero for an error
// that is no cancellation, and for a run recorded before this.
//
// The version is asked only once something was cancelled, the one path where
// the histories differ. ctx MUST be the calling goroutine's own.
func resumedInPlace(ctx workflow.Context, pauseCtrl *PauseController, err error) (resumed bool, end error) {
	var canceled *temporal.CanceledError
	if !errors.As(err, &canceled) ||
		workflow.GetVersion(ctx, resumeInPlaceChangeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return false, nil
	}
	pauseCtrl.DoCheckPause(ctx)
	// A genuine CancelWorkflow (not a pause) must still unwind.
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if stoppedMidStep(ctx, pauseCtrl) {
		return false, ErrThreadCancelled
	}
	// Asked after the pause: the loop can end during it.
	if parallelLoopFrom(ctx).isOver() {
		return false, err
	}
	// Yield so replay does not trip deadlock detection.
	_ = workflow.Sleep(ctx, 0)
	return true, nil
}

// untilNotPaused runs call, and again after each pause that cut it off.
func untilNotPaused(ctx workflow.Context, pauseCtrl *PauseController, call func() error) error {
	for {
		err := call()
		resumed, end := resumedInPlace(ctx, pauseCtrl, err)
		if end != nil {
			return end
		}
		if !resumed {
			return err
		}
	}
}
