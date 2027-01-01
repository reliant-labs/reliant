// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/writeledger"
	"github.com/reliant-labs/reliant/internal/serveraction"
	activitytypes "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// A write whose step was cut off after its request may have gone out is not
// sent again by the step's next attempt or start; the ledger recognises it
// (writeledger's cutoff.go). What the step ends with depends on what cut it
// off:
//
//   - its worker died: it answers the graph with is_error and error_code
//     outcome_unknown, and the run goes on;
//   - the step was started again (after a pause, an interrupt, or when its
//     retries had run out): it fails, so that the run pauses and a person
//     decides; with nobody present it answers outcome_unknown, since the step
//     did nothing wrong;
//   - its own `timeout` ran out: it fails, as a step that runs out of time
//     always has. The run pauses, and continuing it is a person's decision to
//     send the request again; with nobody present the run ends.
//
// A write the provider had confirmed, with only its answer lost, never pauses:
// continuing would make it a second time.

// ErrorCodeOutcomeUnknown is the error_code of a step whose write may or may
// not have gone through.
const ErrorCodeOutcomeUnknown = "outcome_unknown"

const (
	wentThroughMessage = "The request went through, but the step was cut off before its answer was saved, so its data is missing. It was not sent again."
	unreadMessage      = "Reliant could not check whether an earlier attempt of this step had already sent the request, so it did not send it. " +
		"Check with the service before you repeat it."
)

// unreadRetryError is an attempt that sent nothing because the ledger could
// not be read, and is tried again (the runtime's selfSchedulingRetry). Typed,
// so that no word of its cause makes it final: a pause would send the request
// again on resume.
type unreadRetryError struct{ *writeledger.UnreadError }

// RetryAfter retries after the step's retry policy's interval.
func (e *unreadRetryError) RetryAfter() (time.Duration, bool) { return 0, true }

// TemporalErrorType names this failure on the workflow side.
func (e *unreadRetryError) TemporalErrorType() string { return "IntegrationWriteUnread" }

// writeKeys are the keys an integration's write goes under: that of the write,
// which stays when the step is started again, and as prior that of this one
// execution, which is what a worker that does not name writes uses. Reliant's
// own actions keep to the execution's: started again, one is a new decision.
func writeKeys(inv serveraction.Invocation, rtx RuntimeContext) (key, prior string) {
	if rtx.WriteID == "" {
		return inv.ExecutionKey, ""
	}
	return inv.PositionKey + "/" + rtx.WriteID, inv.ExecutionKey
}

// writeCutOff is what the step ends with when runErr says that its write was
// not sent because of an earlier attempt; cut is false for any other call.
func writeCutOff(ctx context.Context, uses string, unattended bool, runErr error) (out *reliantv1.ActionOutput, failure error, cut bool) {
	var unread *writeledger.UnreadError
	if errors.As(runErr, &unread) {
		if info := activity.GetInfo(ctx); info.Attempt < stepMaxAttempts(info) {
			return nil, &unreadRetryError{unread}, true
		}
		return failedAction(uses, ErrorCodeOutcomeUnknown, unreadMessage), nil, true
	}
	var earlier *writeledger.CutOffError
	if !errors.As(runErr, &earlier) {
		return nil, nil, false
	}
	known := activitytypes.WriteCutOffMessage
	if earlier.Forgotten {
		known = activitytypes.WriteForgottenMessage
	}
	switch {
	case earlier.WentThrough:
		return failedAction(uses, ErrorCodeOutcomeUnknown, wentThroughMessage), nil, true
	case earlier.Restarted && unattended, !earlier.Restarted && !earlier.RanOutOfTime:
		return failedAction(uses, ErrorCodeOutcomeUnknown, known), nil, true
	}
	message, errType := known+activitytypes.WriteCutOffResume, activitytypes.WriteCutOffErrType
	if unattended {
		message, errType = known, activitytypes.WriteCutOffUnattendedErrType
	}
	return nil, temporal.NewApplicationErrorWithOptions(message, errType,
		temporal.ApplicationErrorOptions{NonRetryable: true, Category: temporal.ApplicationErrorCategoryBenign}), true
}
