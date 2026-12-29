// Copyright (c) 2025 Reliant Labs
package types

// The messages a call_llm activity saves on its own account, each under
// ActivityMessageKey with its kind.
const (
	// MessageKindPartial is the reply of a turn cut off mid-stream. The key is
	// also what marks the row as a partial: the complete reply of the same
	// activity may take its place, and nothing else may.
	MessageKindPartial = "partial"
	// MessageKindContinue is the hidden message that continues a cut-off turn.
	MessageKindContinue = "resume-continue"
	// MessageKindNudge is the hidden message that continues a turn the harness
	// asked to go on; the continuation's kind follows it.
	MessageKindNudge = "continuation"
	// MessageKindNotice is a provider notice; what it announces follows it.
	MessageKindNotice = "notice"
)

// ActivityMessageKey is the idempotency key of a message one activity saves.
// Temporal keeps an activity's id across its attempts and never reuses it
// within a run, but numbers every run afresh, so the key needs the run id: with
// it, a retry finds the row an earlier attempt saved and a later run does not.
func ActivityMessageKey(workflowID, runID, activityID, kind string) string {
	return workflowID + "-" + runID + "-" + activityID + "|" + kind
}

// NodeMessageKey is the idempotency key of the message a node's save_message
// writes for the activity that ran the node. workflowID is the node's own, a
// sub-agent's inside its parent's Temporal run, where ActivityMessageKey takes
// the Temporal run's.
func NodeMessageKey(workflowID, runID, activityID string) string {
	return workflowID + "-" + runID + "-" + activityID + "-save"
}

// MessageIdentity says which message a write is, for the retries of the
// activity that writes it.
type MessageIdentity struct {
	// Key is the idempotency key the message is saved under.
	Key string
	// Attempt is the activity attempt that writes it.
	Attempt int32
	// ReplaceOnRetry says Key names one activity of one run, so a row under it
	// is this activity's own and a later attempt may replace it, or save its
	// message after it. Never set it for a key that another run can reach.
	ReplaceOnRetry bool
	// PartialKey is the key under which the same activity saves the reply of a
	// turn that was cut off; the complete reply takes that row's place.
	PartialKey string
}
