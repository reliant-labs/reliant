// Copyright (c) 2026 Reliant Labs
package types

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strconv"
)

// RunStepRequestID is the transport id of the command a run step's activity
// sends, from the activity's own identity: the same on every attempt of one
// scheduled activity, and on no other. Temporal keeps the activity id across
// retries and never reuses it within a run, and the run id tells runs apart.
// A hash, so it fits the request-id alphabet whatever the ids contain.
//
// A dispatch scheduled by a workflow that names its command's id
// (RunRequestIDKey, RunStepDispatchRequestID) sends under that one instead;
// this is the id of every other, and the workflow derives it from a failed
// activity's id to name the command a dispatch it did not name may have left
// running.
func RunStepRequestID(workflowID, runID, activityID string) string {
	sum := sha256.Sum256([]byte(workflowID + "\x00" + runID + "\x00" + activityID))
	return "runstep-" + hex.EncodeToString(sum[:16])
}

// RunStepDispatchRequestID is the id of the command of a workflow run's nth
// run-step dispatch (n counts every run-step dispatch of the run, whichever
// executor makes it). The workflow mints it before it schedules the activity,
// so it knows the command's id whatever the dispatch ends with — a cancel
// included, which returns nothing from the activity.
func RunStepDispatchRequestID(workflowID, runID string, n int) string {
	return RunStepRequestID(workflowID, runID, "dispatch/"+strconv.Itoa(n))
}

// runStepRequestIDPattern is the shape of every id the two functions mint.
var runStepRequestIDPattern = regexp.MustCompile(`^runstep-[0-9a-f]{32}$`)

// IsRunStepRequestID reports whether id is one RunStepRequestID mints.
func IsRunStepRequestID(id string) bool {
	return runStepRequestIDPattern.MatchString(id)
}

// Run step inputs the workflow sets for a dispatch (handlers.
// ExecuteRunStepInput): the id its command travels under, and the ids of the
// step's earlier dispatches whose commands may still run.
const (
	RunRequestIDKey        = "run_request_id"
	UnsettledRequestIDsKey = "unsettled_request_ids"
	StoppedRequestIDsKey   = "stopped_request_ids"
)
