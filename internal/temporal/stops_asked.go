// Copyright (c) 2027 Reliant Labs
package temporal

import (
	"context"
	"fmt"

	"go.temporal.io/api/enums/v1"
)

// The signals that pause and resume a run (workflow.SignalPause and
// SignalResume, which this package cannot import).
const (
	signalPause  = "signal.pause"
	signalResume = "signal.resume"
)

// StopRequests is what a run that has not reached its first pause check was
// asked to stop for.
type StopRequests struct {
	// Paused: the run will stop at its first pause check. A resume takes back
	// the pauses before it.
	Paused bool
	// Cancelled: the run was asked to cancel, or was terminated.
	Cancelled bool
}

// StopsAsked reads what the execution runID of workflowID was asked to stop
// for from its history so far. It is meant for a run that is starting, whose
// history is short.
func StopsAsked(ctx context.Context, reader HistoryReader, workflowID, runID string) (StopRequests, error) {
	var asked StopRequests
	iter := reader.GetWorkflowHistory(ctx, workflowID, runID, false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	for iter.HasNext() {
		ev, err := iter.Next()
		if err != nil {
			return StopRequests{}, fmt.Errorf("read the history of %s run %s: %w", workflowID, runID, err)
		}
		switch ev.GetEventType() {
		case enums.EVENT_TYPE_WORKFLOW_EXECUTION_SIGNALED:
			switch ev.GetWorkflowExecutionSignaledEventAttributes().GetSignalName() {
			case signalPause:
				asked.Paused = true
			case signalResume:
				asked.Paused = false
			}
		case enums.EVENT_TYPE_WORKFLOW_EXECUTION_CANCEL_REQUESTED, enums.EVENT_TYPE_WORKFLOW_EXECUTION_TERMINATED:
			asked.Cancelled = true
		}
	}
	return asked, nil
}
