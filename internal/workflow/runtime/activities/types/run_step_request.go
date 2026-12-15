// Copyright (c) 2026 Reliant Labs
package types

import (
	"crypto/sha256"
	"encoding/hex"
)

// RunStepRequestID is the transport id of the command a run step's activity
// sends: the same on every attempt of one scheduled activity, and on no
// other. Temporal keeps the activity id across retries and never reuses it
// within a run, and the run id tells runs apart, so a re-dispatch (a new
// activity) gets a new id. A hash, so it fits the request-id alphabet
// whatever the ids contain.
//
// The activity derives it from its own info; the workflow derives it from a
// failed activity's id, to name the command that dispatch may have left
// running when it dispatches the step again (UnsettledRequestIDsKey). Both
// must agree, which is why it lives here.
func RunStepRequestID(workflowID, runID, activityID string) string {
	sum := sha256.Sum256([]byte(workflowID + "\x00" + runID + "\x00" + activityID))
	return "runstep-" + hex.EncodeToString(sum[:16])
}

// UnsettledRequestIDsKey is the run step input carrying the request ids of
// the step's earlier dispatches whose commands may still run (newest first):
// handlers.ExecuteRunStepInput.UnsettledRequestIDs.
const UnsettledRequestIDsKey = "unsettled_request_ids"

// MaxUnsettledRequestIDs bounds that list. Each is one status question to the
// machine before the step runs; a step re-dispatched this often without a
// verdict has long since paused for good.
const MaxUnsettledRequestIDs = 8
