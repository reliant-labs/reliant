// Copyright (c) 2025 Reliant Labs
package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chatmarkers"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// The run event log is a projection of the chat update ledger: every
// chat_updates insert (AppendChatUpdate, SaveMessageAtomic) appends the run
// event it maps to, in the same transaction, right after its head
// (ApplyChatUpdateHead). An update type that maps to nothing costs nothing: no
// JSON parse and no statement. dev-docs/design/run-event-log.md has the design,
// the full mapping and its gaps.

// runLogDraft is one ledger row's run event before its run and seq are known.
type runLogDraft struct {
	typ core.RunLogEventType
	// workflowID is the workflow the update names, the one that wrote it; ""
	// means the update names none, and the chat's current run
	// (chats.workflow_id) stands in.
	workflowID string
	// rootRun is set when workflowID IS the root run (a root run's own
	// status), so no walk up workflows.parent_id is needed.
	rootRun bool
	payload map[string]any
}

// ProjectRunEvent appends the run event row maps to, if any, to its root run's
// log. It MUST run in the transaction that inserted row, after the row's chat
// sequence was allocated (projectRunEventSQL explains the lock order). An
// update that maps to no event, or whose run cannot be resolved, writes
// nothing and is not an error: the ledger write never fails for its
// projection's sake.
func ProjectRunEvent(ctx context.Context, db orm.Context, row *ChatUpdate) error {
	draft, ok := mapChatUpdateToRunEvent(row.UpdateType, row.EntityID, row.Data)
	if !ok {
		return nil
	}
	return appendRunEvent(ctx, db, row.ChatID, row.ID, row.CreatedAt, draft)
}

// projectSavedMessage is SaveMessageAtomic's projection: an assistant message
// a workflow wrote is message.completed. The write carries the role and the
// workflow, so nothing is parsed. A write announced as another update type is
// projected as any ledger row is.
func projectSavedMessage(ctx context.Context, db orm.Context, w AtomicMessageWrite, row *ChatUpdate) error {
	if w.ChatUpdateType != reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_MESSAGE {
		return ProjectRunEvent(ctx, db, row)
	}
	if w.Role != reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT ||
		w.WorkflowID == nil || *w.WorkflowID == "" {
		return nil
	}
	payload := map[string]any{"message_id": w.MessageID, "thread": w.ThreadID, "role": "assistant"}
	if w.NodeID != nil && *w.NodeID != "" {
		payload["node_id"] = *w.NodeID
	}
	return appendRunEvent(ctx, db, row.ChatID, row.ID, row.CreatedAt, runLogDraft{
		typ:        core.RunLogMessageCompleted,
		workflowID: *w.WorkflowID,
		payload:    payload,
	})
}

func appendRunEvent(ctx context.Context, db orm.Context, chatID, sourceID string, occurredAt time.Time, d runLogDraft) error {
	payload, err := json.Marshal(d.payload)
	if err != nil {
		return fmt.Errorf("marshal run event payload: %w", err)
	}
	var rootRun, lifecycle *string
	if d.rootRun {
		rootRun = &d.workflowID
	}
	if d.typ.IsLifecycle() {
		t := string(d.typ)
		lifecycle = &t
	}
	if _, err := db.Exec(ctx, projectRunEventSQL,
		chatID, d.workflowID, rootRun, string(d.typ), lifecycle,
		string(payload), sourceID, occurredAt, core.RunLogEventVersion, core.RunLogSourceChatUpdate,
	); err != nil {
		return fmt.Errorf("project run event %s: %w", d.typ, err)
	}
	return nil
}

// projectRunEventSQL appends one event to its root run's log, in ONE
// statement:
//
//   - target: the workflow the update names ($2), else the chat's current
//     run (chats.workflow_id);
//   - chain/root: the root run, validated against this chat's workflows when
//     the caller supplies $3, else the walk from target up workflows.parent_id,
//     staying within this chat and at most 64 deep (a stop for a
//     cycle a bad row would make). No root, no event;
//   - ctr: the run's next seq from run_event_log_counters. The upsert's row
//     lock is held to COMMIT, so a run's seq order is its commit order and a
//     reader resuming at `seq > after_seq` never skips a row that commits
//     later; a rollback takes the number back, so the seqs stay dense.
//     It also keeps the run's lifecycle (its last run.* event): a run.*
//     event equal to the current one (a retried activity's repeat; a
//     "started" while started or resumed) is dropped by the DO UPDATE's
//     WHERE, consuming no seq, and a "started" after run.paused is recorded
//     as run.resumed;
//   - hook: the event's webhook fan-out row (webhook_outbox), when the run's
//     org has an enabled webhook endpoint whose filter admits the type. It
//     is written by this same statement, so an event has an outbox row
//     exactly when its log row commits, and the fan-out can never miss one
//     (internal/webhookout, dev-docs/design/webhooks-out.md). An org with no
//     endpoint pays three primary-key/index probes and writes nothing;
//   - the log row itself, under the seq ctr returned.
//
// Lock order: every caller runs in the transaction of a ledger write, which
// took the chat's update_stream_counters row first (AllocateUpdateSequence,
// saveMessageAtomicSQL), and a run belongs to one chat, so taking the run's
// counter second adds no cycle: writers of one run are already serialized by
// its chat's counter, and nothing takes a run counter before a chat counter.
//
// $1 chat, $2 the named workflow or "", $3 the root run or NULL, $4 event
// type, $5 the lifecycle event (the type, for run.*) or NULL, $6 payload,
// $7 source id, $8 occurred_at, $9 event version, $10 source kind.
const projectRunEventSQL = `
WITH RECURSIVE
target AS (
    SELECT COALESCE(NULLIF($2::text, ''), (SELECT c.workflow_id FROM chats c WHERE c.id = $1::text)) AS id
),
chain AS (
    SELECT w.id, w.parent_id, 1 AS depth
      FROM workflows w, target t
     WHERE $3::text IS NULL AND w.id = t.id AND w.chat_id = $1::text
    UNION ALL
    SELECT w.id, w.parent_id, chain.depth + 1
      FROM chain JOIN workflows w ON w.id = chain.parent_id
     WHERE chain.depth < 64 AND w.chat_id = $1::text
),
root AS (
    SELECT w.id FROM workflows w
     WHERE w.id = $3::text AND w.chat_id = $1::text AND w.parent_id IS NULL
    UNION ALL
    SELECT chain.id FROM chain WHERE chain.parent_id IS NULL
    LIMIT 1
),
ctr AS (
    INSERT INTO run_event_log_counters AS c (run_id, chat_id, last_seq, lifecycle)
    SELECT root.id, $1::text, 1, $5::text FROM root
    ON CONFLICT (run_id) DO UPDATE SET
        last_seq = c.last_seq + 1,
        lifecycle = CASE
            WHEN excluded.lifecycle IS NULL THEN c.lifecycle
            WHEN excluded.lifecycle = 'run.started' AND c.lifecycle = 'run.paused' THEN 'run.resumed'
            ELSE excluded.lifecycle
        END
    WHERE excluded.lifecycle IS NULL
       OR c.lifecycle IS NULL
       OR NOT (excluded.lifecycle = c.lifecycle
               OR (excluded.lifecycle = 'run.started' AND c.lifecycle = 'run.resumed'))
    RETURNING c.run_id, c.last_seq, c.lifecycle
),
hook AS (
    INSERT INTO webhook_outbox (run_id, seq, org_id, event_type)
    SELECT ctr.run_id, ctr.last_seq, o.org_id,
           CASE WHEN $5::text IS NULL THEN $4::text ELSE ctr.lifecycle END
      FROM ctr
      CROSS JOIN LATERAL (
          SELECT COALESCE(w.org_id, ch.org_id) AS org_id
            FROM workflows w LEFT JOIN chats ch ON ch.id = w.chat_id
           WHERE w.id = ctr.run_id) o
     WHERE o.org_id IS NOT NULL
       AND EXISTS (
           SELECT 1 FROM webhook_endpoints e
            WHERE e.org_id = o.org_id AND e.enabled
              AND (cardinality(e.event_types) = 0
                   OR (CASE WHEN $5::text IS NULL THEN $4::text ELSE ctr.lifecycle END) = ANY(e.event_types)))
)
INSERT INTO run_event_log (run_id, seq, chat_id, workflow_id, event_type, event_version,
                           source_kind, source_id, payload, occurred_at)
SELECT ctr.run_id, ctr.last_seq, $1::text, COALESCE((SELECT id FROM target), ctr.run_id),
       CASE WHEN $5::text IS NULL THEN $4::text ELSE ctr.lifecycle END, $9::smallint,
       $10::text, $7::text, $6::jsonb, $8::timestamptz
  FROM ctr`

// mapChatUpdateToRunEvent is the mapping from one ledger row to its run event.
// It parses data only for the types that can map; ok is false for every row
// that is no run event. The table in dev-docs/design/run-event-log.md is its
// specification, and run_event_log_projection_test.go its table test.
func mapChatUpdateToRunEvent(t reliantv1.ChatUpdateType, entityID, data string) (runLogDraft, bool) {
	switch t {
	case reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_WORKFLOW_STATUS:
		return mapWorkflowStatus(data)
	case reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_NODE_EXECUTION:
		return mapNodeExecution(entityID, data)
	case reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_APPROVAL:
		return mapApproval(data)
	case reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_QUESTION:
		return mapQuestion(data)
	case reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_TOOL_CALL:
		return mapToolCall(data)
	case reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_ERROR:
		return mapBudgetError(data)
	}
	return runLogDraft{}, false
}

// mapWorkflowStatus: a ROOT run's status is its run.* event. A child's is not
// (its spawning node's node.* events cover it).
func mapWorkflowStatus(data string) (runLogDraft, bool) {
	var u struct {
		WorkflowID       string `json:"workflow_id"`
		WorkflowName     string `json:"workflow_name"`
		Status           string `json:"status"`
		ParentWorkflowID string `json:"parent_workflow_id"`
		Outcome          string `json:"outcome"`
		Resumed          bool   `json:"resumed"`
	}
	if json.Unmarshal([]byte(data), &u) != nil || u.WorkflowID == "" || u.ParentWorkflowID != "" {
		return runLogDraft{}, false
	}
	var typ core.RunLogEventType
	switch u.Status {
	case "started":
		typ = core.RunLogRunStarted
		if u.Resumed {
			typ = core.RunLogRunResumed
		}
	case "paused":
		typ = core.RunLogRunPaused
	case "completed":
		typ = core.RunLogRunCompleted
		if u.Outcome == "failure" {
			typ = core.RunLogRunFailed
		}
	case "failed":
		typ = core.RunLogRunFailed
	case "cancelled":
		typ = core.RunLogRunCanceled
	default:
		return runLogDraft{}, false
	}
	payload := map[string]any{"workflow_name": u.WorkflowName, "status": u.Status}
	if u.Outcome != "" {
		payload["outcome"] = u.Outcome
	}
	return runLogDraft{typ: typ, workflowID: u.WorkflowID, rootRun: true, payload: payload}, true
}

// mapNodeExecution maps a node's status (the NodeExecutionStatus number the
// event carries). PENDING is no event; CANCELLED, which no writer emits
// today, would be node.failed with status "cancelled".
func mapNodeExecution(entityID, data string) (runLogDraft, bool) {
	var u struct {
		NodeID       string                        `json:"node_id"`
		NodeType     string                        `json:"node_type"`
		Status       reliantv1.NodeExecutionStatus `json:"status"`
		WorkflowID   string                        `json:"workflow_id"`
		ParentNodeID string                        `json:"parent_node_id"`
		DurationMs   *int64                        `json:"duration_ms"`
		ErrorMessage string                        `json:"error_message"`
		Iteration    *int                          `json:"iteration"`
	}
	if json.Unmarshal([]byte(data), &u) != nil || u.NodeID == "" {
		return runLogDraft{}, false
	}
	if u.WorkflowID == "" {
		// The entity is "<workflow>:<node>".
		u.WorkflowID, _, _ = strings.Cut(entityID, ":")
	}
	var typ core.RunLogEventType
	var status string
	switch u.Status {
	case reliantv1.NodeExecutionStatus_NODE_EXECUTION_STATUS_RUNNING:
		typ, status = core.RunLogNodeStarted, "running"
	case reliantv1.NodeExecutionStatus_NODE_EXECUTION_STATUS_COMPLETED:
		typ, status = core.RunLogNodeCompleted, "completed"
	case reliantv1.NodeExecutionStatus_NODE_EXECUTION_STATUS_SKIPPED:
		typ, status = core.RunLogNodeCompleted, "skipped"
	case reliantv1.NodeExecutionStatus_NODE_EXECUTION_STATUS_FAILED:
		typ, status = core.RunLogNodeFailed, "failed"
	case reliantv1.NodeExecutionStatus_NODE_EXECUTION_STATUS_CANCELLED:
		typ, status = core.RunLogNodeFailed, "cancelled"
	default:
		return runLogDraft{}, false
	}
	payload := map[string]any{"node_id": u.NodeID, "node_type": u.NodeType, "status": status}
	if status == "skipped" {
		payload["skipped"] = true
	}
	if u.ParentNodeID != "" {
		payload["parent_node_id"] = u.ParentNodeID
	}
	if u.Iteration != nil {
		payload["iteration"] = *u.Iteration
	}
	if u.DurationMs != nil {
		payload["duration_ms"] = *u.DurationMs
	}
	if u.ErrorMessage != "" {
		payload["error_message"] = u.ErrorMessage
	}
	return runLogDraft{typ: typ, workflowID: u.WorkflowID, payload: payload}, true
}

// mapApproval: pending is approval.requested; every resolution (approved,
// denied, expired, cancelled) is approval.decided with its status.
func mapApproval(data string) (runLogDraft, bool) {
	var u struct {
		ID           string          `json:"id"`
		ApprovalType json.RawMessage `json:"approval_type"`
		Status       string          `json:"status"`
		Title        string          `json:"title"`
		WorkflowID   string          `json:"workflow_id"`
		ThreadID     string          `json:"thread_id"`
		// DecidedBy attributes the decision: {"kind": "user", "user_id"}
		// for a person's in the app (absent on an update written before
		// it was recorded, which was the chat owner's), {"kind":
		// "end_user", "end_user_id", "via_app_user_id"} for a Reliant
		// Engine end user's.
		DecidedBy map[string]any `json:"decided_by"`
	}
	if json.Unmarshal([]byte(data), &u) != nil || u.ID == "" {
		return runLogDraft{}, false
	}
	typ := core.RunLogApprovalDecided
	switch u.Status {
	case "pending":
		typ = core.RunLogApprovalRequested
	case "approved", "denied", "expired", "cancelled":
	default:
		return runLogDraft{}, false
	}
	payload := map[string]any{"approval_id": u.ID, "status": u.Status, "title": u.Title}
	if len(u.ApprovalType) > 0 {
		payload["approval_type"] = u.ApprovalType
	}
	if u.ThreadID != "" {
		payload["thread_id"] = u.ThreadID
	}
	if typ == core.RunLogApprovalDecided && len(u.DecidedBy) > 0 {
		payload["decided_by"] = u.DecidedBy
	}
	return runLogDraft{typ: typ, workflowID: u.WorkflowID, payload: payload}, true
}

// mapQuestion: pending is question.asked; resolved (answered, closed, or
// withdrawn by its agent, which carries withdrawn_reason) is
// question.answered. The answer itself is read by question id.
func mapQuestion(data string) (runLogDraft, bool) {
	var u core.QuestionUpdate
	if json.Unmarshal([]byte(data), &u) != nil || u.QuestionID == "" {
		return runLogDraft{}, false
	}
	var typ core.RunLogEventType
	switch u.Status {
	case "pending":
		typ = core.RunLogQuestionAsked
	case "resolved":
		typ = core.RunLogQuestionAnswered
	default:
		return runLogDraft{}, false
	}
	payload := map[string]any{"question_id": u.QuestionID, "status": u.Status}
	if u.ThreadID != "" {
		payload["thread_id"] = u.ThreadID
	}
	if u.StepID != "" {
		payload["node_id"] = u.StepID
	}
	if u.ToolCallID != "" {
		payload["tool_call_id"] = u.ToolCallID
	}
	if u.Async {
		payload["async"] = true
	}
	if u.WithdrawnReason != "" {
		payload["withdrawn_reason"] = u.WithdrawnReason
	}
	return runLogDraft{typ: typ, workflowID: u.WorkflowID, payload: payload}, true
}

// mapToolCall: the "executing" status, which ExecuteTools emits once when a
// call starts, is tool.called. The update names no workflow, so the chat's
// current run stands in; it carries no arguments, but names the connection
// an integration call says it uses (connection_id), never its credential.
func mapToolCall(data string) (runLogDraft, bool) {
	var u struct {
		ToolCallID string `json:"tool_call_id"`
		ToolName   string `json:"tool_name"`
		Status     string `json:"status"`
		NodeID     string `json:"node_id"`
		// ConnectionID is the connection an integration call names: an id,
		// never a credential.
		ConnectionID string `json:"connection_id"`
	}
	if json.Unmarshal([]byte(data), &u) != nil || u.ToolCallID == "" || u.Status != "executing" {
		return runLogDraft{}, false
	}
	payload := map[string]any{"tool_call_id": u.ToolCallID, "tool_name": u.ToolName}
	if u.NodeID != "" {
		payload["node_id"] = u.NodeID
	}
	if u.ConnectionID != "" {
		payload["connection_id"] = u.ConnectionID
	}
	return runLogDraft{typ: core.RunLogToolCalled, payload: payload}, true
}

// The org policy refusals that are a budget: the spend caps
// (orgpolicy.ReasonMemberSpendCapReached, ReasonOrgSpendCapReached; a test
// pins them, as orgpolicy cannot be imported here).
const (
	budgetMemberSpendCapReached = "member_spend_cap_reached"
	budgetOrgSpendCapReached    = "org_spend_cap_reached"
)

// mapBudgetError: an error whose message carries the org-policy refusal
// marker for a spend cap is budget.exceeded. Most errors are not, and are
// rejected before any parse.
func mapBudgetError(data string) (runLogDraft, bool) {
	if !strings.Contains(data, string(chatmarkers.KindOrgPolicyRefused)) {
		return runLogDraft{}, false
	}
	var u struct {
		ID           string `json:"id"`
		ErrorMessage string `json:"error_message"`
		WorkflowID   string `json:"workflow_id"`
		Thread       string `json:"thread"`
	}
	if json.Unmarshal([]byte(data), &u) != nil {
		return runLogDraft{}, false
	}
	kind, reason, found := chatmarkers.Extract(u.ErrorMessage)
	if !found || kind != chatmarkers.KindOrgPolicyRefused ||
		(reason != budgetMemberSpendCapReached && reason != budgetOrgSpendCapReached) {
		return runLogDraft{}, false
	}
	payload := map[string]any{"reason": reason}
	if u.ID != "" {
		payload["error_id"] = u.ID
	}
	if u.Thread != "" {
		payload["thread"] = u.Thread
	}
	return runLogDraft{typ: core.RunLogBudgetExceeded, workflowID: u.WorkflowID, payload: payload}, true
}
