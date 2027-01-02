// Copyright (c) 2027 Reliant Labs
package workflow

import (
	"context"
	"errors"
	"fmt"

	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/workflowservice/v1"
)

// PauseStanding is what an open run was last asked by a pause or resume signal,
// whatever its row says.
type PauseStanding int

const (
	// PauseUnknown: it could not be told.
	PauseUnknown PauseStanding = iota
	// PauseStands: the newest of these signals is a pause. Only a resume ends
	// it, so the run stands still or will at its next pause check.
	PauseStands
	// NoPauseStands: the newest is a resume, or there is none.
	NoPauseStands
)

const (
	standingPageSize = 1000
	// standingScanLimit bounds the events LatestPauseStanding reads.
	standingScanLimit = 10000
)

// errStandingUnknown is LatestPauseStanding's for a history that was readable
// and did not answer within standingScanLimit, or belongs to a closed run.
var errStandingUnknown = errors.New("the history does not say whether a pause stands")

// LatestPauseStanding reads the history of workflowID's current execution from
// its newest event back to the last pause or resume signal. The caller bounds
// the time with ctx. PauseUnknown always comes with an error.
//
// Order is all that counts: no time in the history is compared with another
// system's.
func LatestPauseStanding(ctx context.Context, reader historyReverseReader, namespace, workflowID string) (PauseStanding, error) {
	var token []byte
	for scanned := 0; scanned < standingScanLimit; {
		resp, err := reader.GetWorkflowExecutionHistoryReverse(ctx, &workflowservice.GetWorkflowExecutionHistoryReverseRequest{
			Namespace:       namespace,
			Execution:       &commonpb.WorkflowExecution{WorkflowId: workflowID},
			MaximumPageSize: standingPageSize,
			NextPageToken:   token,
		})
		if err != nil {
			return PauseUnknown, fmt.Errorf("read history of %s backward: %w", workflowID, err)
		}
		for _, event := range resp.GetHistory().GetEvents() {
			scanned++
			switch event.GetEventType() {
			case enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_SIGNALED:
				switch event.GetWorkflowExecutionSignaledEventAttributes().GetSignalName() {
				case SignalPause:
					return PauseStands, nil
				case SignalResume:
					return NoPauseStands, nil
				}
			case enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED,
				enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_FAILED,
				enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_TIMED_OUT,
				enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_CANCELED,
				enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_TERMINATED,
				enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_CONTINUED_AS_NEW:
				return PauseUnknown, fmt.Errorf("%s has closed: %w", workflowID, errStandingUnknown)
			}
		}
		if token = resp.GetNextPageToken(); len(token) == 0 {
			if scanned == 0 {
				return PauseUnknown, fmt.Errorf("%s has no events: %w", workflowID, errStandingUnknown)
			}
			return NoPauseStands, nil
		}
	}
	return PauseUnknown, fmt.Errorf("%s: none in its last %d events: %w", workflowID, standingScanLimit, errStandingUnknown)
}
