// Copyright (c) 2027 Reliant Labs
package workflow

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/workflowservice/v1"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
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

// standingTimeout bounds PauseStanding: whoever continues a chat waits for it.
const standingTimeout = 3 * time.Second

// PauseStanding is LatestPauseStanding for workflowID, read within
// standingTimeout.
func (ps *PauseService) PauseStanding(ctx context.Context, workflowID string) (PauseStanding, error) {
	ctx, cancel := context.WithTimeout(ctx, standingTimeout)
	defer cancel()
	return LatestPauseStanding(ctx, ps.temporalClient.WorkflowService(), resetNamespace(ps.namespace), workflowID)
}

// errHoldUnsettled: a pause may still be on its way to the run.
var errHoldUnsettled = svcerr.Unavailable("This chat was on hold until a moment ago. Try again in a minute.")

// SettleEndedHold settles held, whose run reads live although it was about to be
// paused for a hold, now that every reason for the hold has ended. standing is
// what the run's history says (PauseStanding). Two cases look alike in the
// database:
//
//   - The run has the pause and its row does not say so. The row is corrected,
//     and the hold stays until the chat's owner continues it. Without the
//     correction a resume would find nothing to resume.
//   - The pause never went out. The run goes on, and its hold is over (goesOn).
//
// The caller has the chat's run-control lock.
func (ps *PauseService) SettleEndedHold(ctx context.Context, held core.HeldLiveChat, standing PauseStanding) (goesOn bool, err error) {
	switch {
	case held.Lasting || !held.RootLive:
		return false, nil
	case standing == PauseStands:
		logging.InfoContext(ctx, "[PauseService] A run paused for a hold read running; its row now says paused",
			"chatID", held.ChatID, "workflowID", held.WorkflowID)
		if err := ps.database.UpdateWorkflowStatus(ctx, held.WorkflowID, db.Paused()); err != nil {
			return false, fmt.Errorf("record the pause of a held run: %w", err)
		}
		return false, ps.database.PauseRunningWorkflowsByChat(ctx, held.ChatID)
	case standing == NoPauseStands && held.SendSettled:
		return true, nil
	}
	return false, errHoldUnsettled
}
