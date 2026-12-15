// Copyright (c) 2025 Reliant Labs
package core

import (
	"encoding/json"
	"time"
)

// The run event log (run_event_log) is Reliant Engine's per-run event stream:
// one append-only log per ROOT run (the workflow StartRun returns), with a
// dense, monotonic Seq a reader resumes from (`seq > after_seq`). It is a
// projection of the chat update ledger, appended in the same transaction as
// each ledger row it maps (store.ProjectRunEvent), so it is exactly as durable
// as the ledger and never a second source of truth.
// dev-docs/design/run-event-log.md has the design, the mapping and its gaps.

// RunLogEventType is one type of the closed, versioned event set
// (dev-docs/design/reliant-engine.md §3.4).
type RunLogEventType string

// The v1 event types. The set is closed: run_event_log's CHECK constraint lists
// exactly RunLogEventTypes, and adding a type is a migration plus a new entry
// here (TestRunLogEventTypesMatchTheCheck pins the two).
const (
	RunLogRunStarted   RunLogEventType = "run.started"
	RunLogRunPaused    RunLogEventType = "run.paused"
	RunLogRunResumed   RunLogEventType = "run.resumed"
	RunLogRunCompleted RunLogEventType = "run.completed"
	RunLogRunFailed    RunLogEventType = "run.failed"
	RunLogRunCanceled  RunLogEventType = "run.canceled"

	RunLogNodeStarted   RunLogEventType = "node.started"
	RunLogNodeCompleted RunLogEventType = "node.completed"
	RunLogNodeFailed    RunLogEventType = "node.failed"

	RunLogApprovalRequested RunLogEventType = "approval.requested"
	RunLogApprovalDecided   RunLogEventType = "approval.decided"
	RunLogQuestionAsked     RunLogEventType = "question.asked"
	RunLogQuestionAnswered  RunLogEventType = "question.answered"

	// RunLogMessageDelta is in the set but never projected: streaming deltas
	// are live-only (NATS) and never reach the ledger.
	RunLogMessageDelta     RunLogEventType = "message.delta"
	RunLogMessageCompleted RunLogEventType = "message.completed"
	RunLogToolCalled       RunLogEventType = "tool.called"

	RunLogBudgetExceeded RunLogEventType = "budget.exceeded"
)

// RunLogEventVersion is the version of the payload shapes this release
// writes (run_event_log.event_version).
const RunLogEventVersion = 1

// RunLogSourceChatUpdate is the source_kind of an event projected from a
// chat_updates row; its source_id is the row's id.
const RunLogSourceChatUpdate = "chat_update"

// RunLogEventTypes is the closed v1 set, in the order §3.4 lists it.
var RunLogEventTypes = []RunLogEventType{
	RunLogRunStarted, RunLogRunPaused, RunLogRunResumed, RunLogRunCompleted, RunLogRunFailed, RunLogRunCanceled,
	RunLogNodeStarted, RunLogNodeCompleted, RunLogNodeFailed,
	RunLogApprovalRequested, RunLogApprovalDecided,
	RunLogQuestionAsked, RunLogQuestionAnswered,
	RunLogMessageDelta, RunLogMessageCompleted,
	RunLogToolCalled,
	RunLogBudgetExceeded,
}

// IsLifecycle reports whether t is a run.* event: the ones that move a run's
// lifecycle state (run_event_log_counters.lifecycle).
func (t RunLogEventType) IsLifecycle() bool {
	switch t {
	case RunLogRunStarted, RunLogRunPaused, RunLogRunResumed, RunLogRunCompleted, RunLogRunFailed, RunLogRunCanceled:
		return true
	}
	return false
}

// RunLogEvent is one row of a run's event log.
type RunLogEvent struct {
	// RunID is the root run the event belongs to.
	RunID string
	// Seq is the event's position in its run's log: 1, 2, 3, ... with no
	// gaps, in commit order.
	Seq    int64
	ChatID string
	// WorkflowID is the (sub)workflow that wrote the event: RunID itself, or
	// a child workflow of it.
	WorkflowID string
	Type       RunLogEventType
	Version    int
	// SourceKind and SourceID name the ledger row the event projects
	// (RunLogSourceChatUpdate, chat_updates.id).
	SourceKind string
	SourceID   string
	// Payload is the event's JSON object. It never carries credentials.
	Payload    json.RawMessage
	OccurredAt time.Time
}
