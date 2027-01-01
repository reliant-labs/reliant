// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for ToolCall: the durable status row of every
// tool call, and the spawn read models joined onto it (P5b lane L1a). Every
// function takes and returns internal/db/core types.
//
// The two upserts run through orm.Context's raw passthrough with bound
// parameters: they carry the call's input and the result's content, which can
// be large, and bun's formatter would write them into the statement text — a
// new prepared statement, parsed whole, on every status transition. The
// reconciler and spawn reads are NewRaw: one statement each, read as SQL.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/uptrace/bun/dialect/pgdialect"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// upsertToolCallSQL writes a tool call, updating it in place on a retry.
//
// Activities that create/update a tool call retry on failure, so the write
// must be idempotent: a retry re-sending the same id updates the row in place
// instead of erroring on the primary key.
//
// Only in place for the SAME chat. The id is the model provider's, and a
// provider can hand two chats the same one; the row belongs to whichever chat
// recorded it first. A write for another chat updates nothing (0 rows), which
// UpsertToolCall reports as core.ErrToolCallIDInAnotherChat. chat_id was never
// in the SET list, so before this guard such a write produced a row that still
// claimed the first chat while carrying the second chat's thread, input and
// status.
//
// background_process_id and daemon_id say together which process on which
// daemon, and a write that does not know them keeps the row's. "Move to
// background" and the daemon's answer to it, which names both, are written by
// two processes at about the same time: a write that put back what its writer
// had read before the answer lost the process id, and nothing could reach the
// process any more. Only a write naming another daemon and no process clears
// the process: that one was the old daemon's.
//
// cpu_ms, peak_memory_bytes and written_bytes are kept the same way: only the
// write that closes a background command knows them.
const upsertToolCallSQL = `
INSERT INTO tool_calls (
    id, chat_id, thread_id, message_id, tool_name, input, status,
    error_message, child_workflow_id, background_process_id,
    requested_at, started_at, completed_at, created_at, updated_at,
    daemon_id, cpu_ms, peak_memory_bytes, written_bytes
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19
)
ON CONFLICT (id) DO UPDATE SET
    thread_id = EXCLUDED.thread_id,
    message_id = EXCLUDED.message_id,
    tool_name = EXCLUDED.tool_name,
    input = EXCLUDED.input,
    status = EXCLUDED.status,
    error_message = EXCLUDED.error_message,
    child_workflow_id = EXCLUDED.child_workflow_id,
    background_process_id = CASE
        WHEN EXCLUDED.background_process_id IS NOT NULL THEN EXCLUDED.background_process_id
        WHEN EXCLUDED.daemon_id <> tool_calls.daemon_id THEN NULL
        ELSE tool_calls.background_process_id
    END,
    daemon_id = COALESCE(EXCLUDED.daemon_id, tool_calls.daemon_id),
    cpu_ms = COALESCE(EXCLUDED.cpu_ms, tool_calls.cpu_ms),
    peak_memory_bytes = COALESCE(EXCLUDED.peak_memory_bytes, tool_calls.peak_memory_bytes),
    written_bytes = COALESCE(EXCLUDED.written_bytes, tool_calls.written_bytes),
    started_at = EXCLUDED.started_at,
    completed_at = EXCLUDED.completed_at,
    updated_at = EXCLUDED.updated_at
WHERE tool_calls.chat_id = EXCLUDED.chat_id
`

// UpsertToolCall writes call, replacing the row with its id when that row is
// the same chat's. A row recorded for another chat is never replaced: the
// write fails with core.ErrToolCallIDInAnotherChat. Upsert rather than insert
// because the writers are Temporal activities, which retry: a retry that
// re-sent the same call must converge on the same row instead of failing on
// the primary key. A call without an id or chat, or completed without
// completed_at, is refused before it reaches the database.
func UpsertToolCall(ctx context.Context, db orm.Context, call *core.ToolCall) error {
	if err := validToolCall(call); err != nil {
		return err
	}
	// ErrorMessage is a failed call's output (the same text its result
	// carries), so it gets the result's protection against bytes PostgreSQL
	// text cannot store (validUTF8).
	res, err := db.Exec(ctx, upsertToolCallSQL,
		call.ID, call.ChatID, call.ThreadID, call.MessageID, call.ToolName, jsonbArg(call.Input), int32(call.Status),
		validUTF8Ptr(call.ErrorMessage), call.ChildWorkflowID, call.BackgroundProcessID,
		call.RequestedAt, call.StartedAt, call.CompletedAt, call.CreatedAt, call.UpdatedAt,
		call.DaemonID, call.CPUMs, call.PeakMemoryBytes, call.WrittenBytes,
	)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		// The only way the upsert writes nothing: the id is held by another
		// chat's call.
		return inAnotherChat(call)
	}
	return nil
}

// toolCallStatusSet and toolCallStatusWhere are what a status write does to the
// row it finds. createToolCallStatusSQL and updateToolCallStatusSQL share them:
// the second names its source row excluded for that. They read the row as it is
// once the statement holds its lock, so an end that landed after the writer's
// own read is seen.
//
// A call ends once. The first terminal write (3 completed, 4 failed, 5
// cancelled: core.ToolCallStatus.IsTerminal) keeps its status, completed_at and
// error_message. Every later one comes from a writer that was not there when
// the call ended and describes it from the outside:
//   - Cleanup's orphan sweep closing a row that was already closed, which
//     moved completed_at on 3 rows in 15 days of the dev stack's data;
//   - a cancel aimed at a sibling tool (every call in a turn shares one
//     context), which used to relabel a COMPLETED call cancelled and erase a
//     result the user had already seen;
//   - an abandoned activity attempt finishing after Temporal re-dispatched it
//     (runtime.shieldFromSpuriousHeartbeatCancel lets a tool outlive a failed
//     heartbeat RPC). The re-dispatch already reported the call interrupted
//     and closed the row; the conversation holds that answer, so the late
//     COMPLETED must not make the durable record disagree with it.
//
// Such a write still brings the other columns it knows. A write that is not
// terminal changes nothing on a closed row, with one exception: the write that
// the same thread's call runs on as a process on a daemon (6 with both ids).
// The call stays as it ended, and the row takes the process, its daemon and
// process_followed_since, so that the reconciler follows a process that
// outlives its call (ListBackgroundedProcessToolCalls). A row follows one
// process, the last one named, and until it has ended a write that names none
// leaves process and daemon alone. A process without a daemon is not followed:
// it is ConvertToBackground's guess, some running process of the chat.
//
// A column the writer left NULL keeps the row's value; background_process_id
// and daemon_id go together as in upsertToolCallSQL. Another chat's row is
// never written.
const toolCallStatusSet = `
    thread_id = COALESCE(excluded.thread_id, tool_calls.thread_id),
    message_id = COALESCE(excluded.message_id, tool_calls.message_id),
    tool_name = COALESCE(NULLIF(excluded.tool_name, ''), tool_calls.tool_name),
    input = COALESCE(excluded.input, tool_calls.input),
    status = CASE WHEN tool_calls.status IN (3, 4, 5) THEN tool_calls.status ELSE excluded.status END,
    error_message = CASE
        WHEN tool_calls.status IN (3, 4, 5) THEN tool_calls.error_message
        ELSE COALESCE(excluded.error_message, tool_calls.error_message)
    END,
    child_workflow_id = COALESCE(excluded.child_workflow_id, tool_calls.child_workflow_id),
    background_process_id = CASE
        WHEN excluded.background_process_id IS NOT NULL THEN excluded.background_process_id
        WHEN tool_calls.process_followed_since IS NOT NULL THEN tool_calls.background_process_id
        WHEN excluded.daemon_id <> tool_calls.daemon_id THEN NULL
        ELSE tool_calls.background_process_id
    END,
    daemon_id = CASE
        WHEN tool_calls.process_followed_since IS NOT NULL AND excluded.background_process_id IS NULL THEN tool_calls.daemon_id
        ELSE COALESCE(excluded.daemon_id, tool_calls.daemon_id)
    END,
    process_followed_since = CASE
        WHEN tool_calls.status IN (3, 4, 5) AND excluded.status = 6 THEN excluded.updated_at
        ELSE tool_calls.process_followed_since
    END,
    cpu_ms = COALESCE(excluded.cpu_ms, tool_calls.cpu_ms),
    peak_memory_bytes = COALESCE(excluded.peak_memory_bytes, tool_calls.peak_memory_bytes),
    written_bytes = COALESCE(excluded.written_bytes, tool_calls.written_bytes),
    started_at = COALESCE(excluded.started_at, tool_calls.started_at),
    completed_at = CASE
        WHEN tool_calls.status IN (3, 4, 5) THEN tool_calls.completed_at
        ELSE COALESCE(excluded.completed_at, tool_calls.completed_at)
    END,
    updated_at = excluded.updated_at
`

const toolCallStatusWhere = `tool_calls.chat_id = excluded.chat_id
  AND (tool_calls.status NOT IN (3, 4, 5) OR excluded.status IN (3, 4, 5)
    OR (excluded.status = 6 AND excluded.background_process_id IS NOT NULL AND excluded.daemon_id IS NOT NULL
      AND (excluded.thread_id = tool_calls.thread_id) IS NOT FALSE))
`

const createToolCallStatusSQL = `
INSERT INTO tool_calls (
    id, chat_id, thread_id, message_id, tool_name, input, status,
    error_message, child_workflow_id, background_process_id,
    requested_at, started_at, completed_at, created_at, updated_at,
    daemon_id, cpu_ms, peak_memory_bytes, written_bytes
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19
)
ON CONFLICT (id) DO UPDATE SET` + toolCallStatusSet + `WHERE ` + toolCallStatusWhere

const updateToolCallStatusSQL = `
UPDATE tool_calls SET` + toolCallStatusSet + `FROM (SELECT
    $1::text AS id, $2::text AS chat_id, $3::text AS thread_id, $4::text AS message_id,
    $5::text AS tool_name, $6::jsonb AS input, $7::integer AS status,
    $8::text AS error_message, $9::text AS child_workflow_id, $10::text AS background_process_id,
    $11::timestamptz AS started_at, $12::timestamptz AS completed_at, $13::timestamptz AS updated_at,
    $14::text AS daemon_id, $15::bigint AS cpu_ms, $16::bigint AS peak_memory_bytes, $17::bigint AS written_bytes
) AS excluded
WHERE tool_calls.id = excluded.id AND ` + toolCallStatusWhere

// CreateToolCallStatus records the status of a call its writer found no row
// for. A row written since is changed by the rule of toolCallStatusSet.
func CreateToolCallStatus(ctx context.Context, db orm.Context, call *core.ToolCall) error {
	if err := validToolCall(call); err != nil {
		return err
	}
	res, err := db.Exec(ctx, createToolCallStatusSQL,
		call.ID, call.ChatID, call.ThreadID, call.MessageID, call.ToolName, jsonbArg(call.Input), int32(call.Status),
		validUTF8Ptr(call.ErrorMessage), call.ChildWorkflowID, call.BackgroundProcessID,
		call.RequestedAt, call.StartedAt, call.CompletedAt, call.CreatedAt, call.UpdatedAt,
		call.DaemonID, call.CPUMs, call.PeakMemoryBytes, call.WrittenBytes,
	)
	return toolCallStatusWritten(ctx, db, call, res, err)
}

// UpdateToolCallStatus records the status of a call its writer found a row
// for, by the rule of toolCallStatusSet. A row deleted since is not made
// again: the write fails with svcerr.NotFound.
func UpdateToolCallStatus(ctx context.Context, db orm.Context, call *core.ToolCall) error {
	if err := identifiedToolCall(call); err != nil {
		return err
	}
	res, err := db.Exec(ctx, updateToolCallStatusSQL,
		call.ID, call.ChatID, call.ThreadID, call.MessageID, call.ToolName, jsonbArg(call.Input), int32(call.Status),
		validUTF8Ptr(call.ErrorMessage), call.ChildWorkflowID, call.BackgroundProcessID,
		call.StartedAt, call.CompletedAt, call.UpdatedAt,
		call.DaemonID, call.CPUMs, call.PeakMemoryBytes, call.WrittenBytes,
	)
	return toolCallStatusWritten(ctx, db, call, res, err)
}

// toolCallStatusWritten tells apart why a status write changed no row: the
// call is over, which is no failure, its id is another chat's call's, or the
// row is gone.
func toolCallStatusWritten(ctx context.Context, db orm.Context, call *core.ToolCall, res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	row, err := FindToolCall(ctx, db, call.ID)
	switch {
	case err != nil:
		return err
	case row == nil:
		return fmt.Errorf("%w: %s", svcerr.NotFound("tool call"), call.ID)
	case row.ChatID != call.ChatID:
		return inAnotherChat(call)
	default:
		return nil
	}
}

// inAnotherChat refuses a write for an id another chat's call holds.
func inAnotherChat(call *core.ToolCall) error {
	return fmt.Errorf("%w: id %q, writing for chat %q", core.ErrToolCallIDInAnotherChat, call.ID, call.ChatID)
}

// identifiedToolCall refuses a call without an id or a chat.
func identifiedToolCall(call *core.ToolCall) error {
	switch {
	case call == nil:
		return fmt.Errorf("tool call cannot be nil")
	case call.ID == "":
		return fmt.Errorf("tool call ID is required")
	case call.ChatID == "":
		return fmt.Errorf("chat ID is required")
	}
	return nil
}

// validToolCall refuses a call no row can be made of.
func validToolCall(call *core.ToolCall) error {
	if err := identifiedToolCall(call); err != nil {
		return err
	}
	// The CHECK constraint rejects this at the database, but failing here
	// names the field instead of surfacing a constraint violation.
	if call.Status == core.ToolCallStatusCompleted && call.CompletedAt == nil {
		return fmt.Errorf("completed tool call requires completed_at")
	}
	return nil
}

// FindToolCall reads one call by id, or nil when no row holds it.
func FindToolCall(ctx context.Context, db orm.Context, id string) (*core.ToolCall, error) {
	row, err := GetToolCallByID(ctx, db, id)
	if err != nil {
		if isMissing(err) {
			return nil, nil
		}
		return nil, err
	}
	return toolCallFromRow(row), nil
}

// ListToolCallsByChat is every call of a chat, in request order.
func ListToolCallsByChat(ctx context.Context, db orm.Context, chatID string) ([]*core.ToolCall, error) {
	return toolCalls(ListToolCall(ctx, db,
		orm.WhereEq(ToolCallFieldChatID, chatID),
		orm.WithOrderBy(ToolCallFieldRequestedAt, orm.Asc)))
}

// ListLiveToolCallsByChat is a chat's non-terminal calls (pending, executing,
// backgrounded), in request order. The snapshot needs these even when their
// message is outside the window, because their status is still changing and
// no block it ships can carry it. The statuses are literals in the statement
// text, which is what lets the planner prove the partial idx_tool_calls_chat_live
// (a few dozen rows database-wide) answers it instead of scanning the chat's
// ~25k terminal calls.
func ListLiveToolCallsByChat(ctx context.Context, db orm.Context, chatID string) ([]*core.ToolCall, error) {
	return toolCalls(ListToolCall(ctx, db,
		orm.WhereEq(ToolCallFieldChatID, chatID),
		orm.WhereIn(ToolCallFieldStatus, []core.ToolCallStatus{core.ToolCallStatusPending, core.ToolCallStatusExecuting, core.ToolCallStatusBackgrounded}),
		orm.WithOrderBy(ToolCallFieldRequestedAt, orm.Asc)))
}

// ListToolCallsByIDs reads calls by primary key, in request order. The lookup
// that cannot miss: a tool-call block always carries its tool_call_id,
// whereas tool_calls.message_id is a link a writer has to remember to set.
func ListToolCallsByIDs(ctx context.Context, db orm.Context, ids []string) ([]*core.ToolCall, error) {
	if len(ids) == 0 {
		return []*core.ToolCall{}, nil
	}
	return toolCalls(ListToolCall(ctx, db,
		orm.WhereIn(ToolCallFieldID, ids),
		orm.WithOrderBy(ToolCallFieldRequestedAt, orm.Asc)))
}

// ListToolCallsByMessageIDs is every call whose message_id is in messageIDs,
// ordered by message then request time: the message read path's batch load.
func ListToolCallsByMessageIDs(ctx context.Context, db orm.Context, messageIDs []string) ([]*core.ToolCall, error) {
	if len(messageIDs) == 0 {
		return []*core.ToolCall{}, nil
	}
	return toolCalls(ListToolCall(ctx, db,
		orm.WhereIn(ToolCallFieldMessageID, messageIDs),
		orm.WithOrderBy(ToolCallFieldMessageID, orm.Asc),
		orm.WithOrderBy(ToolCallFieldRequestedAt, orm.Asc)))
}

// listStrandedSpawnToolCallsSQL: spawn tool calls whose child workflow is
// terminal but which never received a result — the join from a finished
// sub-agent back to its parent, broken.
//
// executeSpawnInline writes the child's terminal workflow status and the
// parent's tool-call result as two separate activities. A worker that dies
// between them leaves the child correctly recorded as finished and the parent's
// call stuck at pending (1) / executing (2) forever. Nothing revisits it:
// Cleanup only runs when a workflow reaches an abnormal terminal path, and it
// is scoped to the ENDING workflow's own thread — the stranded row belongs to
// the still-live PARENT's thread, so it is outside every scope that cleans.
// Observed on real data: a child failed at 22:16:54 (a worker restart is in the
// logs at 22:08) and its parent's spawn call was still "executing" 49 hours
// later, with the sub-agent's work silently dropped.
//
// Anchored on the same durable evidence callIsStillLive already trusts —
// tool_calls.child_workflow_id joined to the child's status — so a row
// returned here is dead by exactly the rule cleanup applies one call at a time.
// Fails CLOSED in the same direction: a child that is still LIVE — active, or
// stopped only because it is paused — is never returned, because fabricating a
// failure for a live spawn writes a lie into conversation history that no
// later pass can distinguish from a real one. A missing result is recoverable;
// an invented one is not.
var listStrandedSpawnToolCallsSQL = `
SELECT ` + columnsOf[ToolCall]("tc") + ` FROM tool_calls tc
JOIN workflows w ON w.id = tc.child_workflow_id
WHERE tc.tool_name = 'spawn'
  AND tc.status IN (1, 2)
  AND w.state = 3 AND w.stop_reason <> 3
  AND NOT EXISTS (
      SELECT 1 FROM tool_call_results r WHERE r.tool_call_id = tc.id
  )
ORDER BY tc.requested_at ASC
`

// ListStrandedSpawnToolCalls returns spawn calls whose child workflow is
// terminal but which never received a result (listStrandedSpawnToolCallsSQL).
func ListStrandedSpawnToolCalls(ctx context.Context, db orm.Context) ([]*core.ToolCall, error) {
	var rows []*ToolCall
	if err := db.Bun().NewRaw(listStrandedSpawnToolCallsSQL).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("failed to list stranded spawn tool calls: %w", err)
	}
	return toolCallsFromRows(rows), nil
}

// listStrandedBackgroundSpawnToolCallsSQL is the async-spawn counterpart to
// listStrandedSpawnToolCallsSQL (spec: async-spawn-and-agent-messaging.md,
// §7.1). A background=true spawn (dispatchSpawnBackground/workflow.go) writes
// tool_calls.status = 6 (backgrounded) AND its tool_call_results row AT
// DISPATCH TIME, before the child has done any work -- so neither "status IN
// (1,2)" nor "NOT EXISTS(tool_call_results)" can ever match one, no matter how
// long its child has been finished with nothing delivered to the parent. The
// durable anchor moves to the mailbox: the detached goroutine that runs the
// child's turns reports its outcome by enqueueing a terminal-kind
// (2=completion, 3=cancelled, 4=failed) agent_messages row addressed to the
// parent thread, keyed by tool_call_id (see EnqueueAgentMessageIfAbsent). A
// worker that dies between the child reaching a terminal workflow status and
// that enqueue landing leaves the exact same silent-drop shape the sync repair
// exists for, just with the join anchor moved from tool_call_results to
// agent_messages.
//
// Same fail-closed discipline as the sync version: a child that is still LIVE
// — active, or stopped only because it is paused — is never returned, because
// fabricating a completion for a live spawn writes a lie into the parent's
// mailbox that no later pass can distinguish from a real one. A missing
// report is recoverable; an invented one is not.
//
// has_report: a terminal child whose report DID land is still returned while
// its row sits at status 6. The report and the status are written by
// different code (the detached goroutine enqueues; nothing on that path moves
// the row), so "reported" never implied "closed" — and filtering reported
// calls out made the close unreachable for exactly the spawns that finished
// normally. Observed: toolu_013CJA3i on chat 8bb0a875 still backgrounded two
// days after its child stopped and its kind=4 report was delivered. The
// caller enqueues only when has_report is false, and closes the row either
// way.
const listStrandedBackgroundSpawnToolCallsSQL = `
SELECT tc.id AS tool_call_id,
       tc.chat_id,
       tc.thread_id AS parent_thread_id,
       w.thread AS child_thread_id,
       w.state AS workflow_state,
       w.stop_reason AS workflow_stop_reason,
       EXISTS (
           SELECT 1 FROM agent_messages m
           WHERE m.chat_id = tc.chat_id AND m.tool_call_id = tc.id AND m.kind IN (2, 3, 4)
       ) AS has_report
FROM tool_calls tc
JOIN workflows w ON w.id = tc.child_workflow_id
WHERE tc.tool_name = 'spawn'
  AND tc.status = 6
  AND w.state = 3 AND w.stop_reason <> 3
ORDER BY tc.requested_at ASC
`

// ListStrandedBackgroundSpawnToolCalls returns backgrounded spawn calls whose
// child workflow is terminal (listStrandedBackgroundSpawnToolCallsSQL).
func ListStrandedBackgroundSpawnToolCalls(ctx context.Context, db orm.Context) ([]*core.StrandedBackgroundSpawn, error) {
	var rows []struct {
		ToolCallID         string  `bun:"tool_call_id"`
		ChatID             string  `bun:"chat_id"`
		ParentThreadID     *string `bun:"parent_thread_id"`
		ChildThreadID      string  `bun:"child_thread_id"`
		WorkflowState      int32   `bun:"workflow_state"`
		WorkflowStopReason int32   `bun:"workflow_stop_reason"`
		HasReport          bool    `bun:"has_report"`
	}
	if err := db.Bun().NewRaw(listStrandedBackgroundSpawnToolCallsSQL).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("failed to list stranded background spawn tool calls: %w", err)
	}
	calls := make([]*core.StrandedBackgroundSpawn, 0, len(rows))
	for _, row := range rows {
		calls = append(calls, &core.StrandedBackgroundSpawn{
			ToolCallID:     row.ToolCallID,
			ChatID:         row.ChatID,
			ParentThreadID: row.ParentThreadID,
			ChildThreadID:  row.ChildThreadID,
			WorkflowStatus: core.WorkflowStatus{
				State:      core.WorkflowState(row.WorkflowState),
				StopReason: core.WorkflowStopReason(row.WorkflowStopReason),
			},
			HasReport: row.HasReport,
		})
	}
	return calls, nil
}

// listBackgroundedProcessToolCallsSQL: every backgrounded call whose outcome
// lives in a daemon's process table — status 6 with no child workflow. Spawns
// are excluded: their outcome is the child workflow, which
// ListStrandedBackgroundSpawnToolCalls reconciles.
//
// Read by the reconciler's background-process sweep, which asks each owning
// daemon whether the process is still running and closes the call when it is
// not. daemon_id and background_process_id are NULL on rows written before
// they were recorded; the sweep closes those only when the user's daemons
// prove the process gone, so they are returned too.
//
// A call that was over before its process was is returned too, while its
// process is followed (toolCallStatusSet): process_followed_since says so, and
// the sweep then asks about the process and leaves the call as it ended.
//
// Two reads, so that each keeps its own partial index: idx_tool_calls_chat_live
// (status IN (1,2,6)), which stays small once the sweep keeps status 6 honest,
// and idx_tool_calls_process_followed.
//
// chat_running (a pending or active workflow of the chat, any thread; served
// by idx_workflows_chat_state) and workspace_archived (the call's thread's
// workspace, else its chat's, has deleted_at) are what the daemon's idle
// reaper needs to stop a finished chat's process.
const listBackgroundedProcessToolCallsSQL = `
SELECT tc.id, tc.chat_id, tc.tool_name, tc.background_process_id, tc.daemon_id,
       tc.requested_at, c.user_id, tc.process_followed_since,
       EXISTS (
         SELECT 1 FROM workflows w
         WHERE w.chat_id = tc.chat_id AND w.state IN (1, 2)
       ) AS chat_running,
       EXISTS (
         SELECT 1 FROM worktrees wt
         WHERE wt.id = COALESCE(th.worktree_id, c.worktree_id)
           AND wt.deleted_at IS NOT NULL
       ) AS workspace_archived
FROM (
  SELECT id, chat_id, thread_id, tool_name, background_process_id, daemon_id, requested_at, NULL::timestamptz AS process_followed_since
  FROM tool_calls
  WHERE status = 6 AND child_workflow_id IS NULL
  UNION ALL
  SELECT id, chat_id, thread_id, tool_name, background_process_id, daemon_id, requested_at, process_followed_since
  FROM tool_calls
  WHERE process_followed_since IS NOT NULL AND status <> 6
) tc
JOIN chats c ON c.id = tc.chat_id
LEFT JOIN threads th ON th.id = tc.thread_id
ORDER BY tc.requested_at ASC
`

// StopFollowingProcess clears process_followed_since, for the process on the
// daemon the caller asked about: a row that names another by now is left alone,
// and nothing else about the call changes.
func StopFollowingProcess(ctx context.Context, db orm.Context, toolCallID string, processID, daemonID *string) error {
	if _, err := db.Exec(ctx, `
UPDATE tool_calls SET process_followed_since = NULL, updated_at = now()
WHERE id = $1 AND process_followed_since IS NOT NULL
  AND background_process_id IS NOT DISTINCT FROM $2::text AND daemon_id IS NOT DISTINCT FROM $3::text`,
		toolCallID, processID, daemonID); err != nil {
		return fmt.Errorf("stop following the process of tool call %s: %w", toolCallID, err)
	}
	return nil
}

// ListBackgroundedProcessToolCalls returns backgrounded calls whose outcome
// lives in a daemon's process table (listBackgroundedProcessToolCallsSQL).
func ListBackgroundedProcessToolCalls(ctx context.Context, db orm.Context) ([]*core.BackgroundedProcessCall, error) {
	var rows []struct {
		ID                  string     `bun:"id"`
		ChatID              string     `bun:"chat_id"`
		ToolName            string     `bun:"tool_name"`
		BackgroundProcessID *string    `bun:"background_process_id"`
		DaemonID            *string    `bun:"daemon_id"`
		RequestedAt         time.Time  `bun:"requested_at"`
		UserID              string     `bun:"user_id"`
		FollowedSince       *time.Time `bun:"process_followed_since"`
		ChatRunning         bool       `bun:"chat_running"`
		WorkspaceArchived   bool       `bun:"workspace_archived"`
	}
	if err := db.Bun().NewRaw(listBackgroundedProcessToolCallsSQL).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("failed to list backgrounded process tool calls: %w", err)
	}
	calls := make([]*core.BackgroundedProcessCall, 0, len(rows))
	for _, row := range rows {
		calls = append(calls, &core.BackgroundedProcessCall{
			ToolCallID:          row.ID,
			ChatID:              row.ChatID,
			ToolName:            row.ToolName,
			UserID:              row.UserID,
			BackgroundProcessID: row.BackgroundProcessID,
			DaemonID:            row.DaemonID,
			RequestedAt:         row.RequestedAt,
			FollowedSince:       row.FollowedSince,
			ChatRunning:         row.ChatRunning,
			WorkspaceArchived:   row.WorkspaceArchived,
		})
	}
	return calls, nil
}

// ToolCallRunID returns the run (workflows.id) whose turn made a tool call in
// chatID, off the message that holds the call; "" when none names one. The
// message is looked up by the call's id (idx_content_blocks_tool_call_id),
// and only in chatID, since a branch copies its parent's blocks, ids included.
func ToolCallRunID(ctx context.Context, db orm.Context, chatID, toolCallID string) (string, error) {
	var ids []string
	if err := db.Bun().NewRaw(`SELECT m.workflow_id FROM message_content_blocks b
		JOIN messages m ON m.id = b.message_id
		WHERE b.tool_call_id = ?0 AND m.chat_id = ?1 AND coalesce(m.workflow_id, '') <> ''
		ORDER BY m.created_at, m.id LIMIT 1`, toolCallID, chatID).Scan(ctx, &ids); err != nil {
		return "", fmt.Errorf("read the run of tool call %s: %w", toolCallID, err)
	}
	if len(ids) == 0 {
		return "", nil
	}
	return ids[0], nil
}

// SpawnToolCallIDsByChildThreadSQL: the spawn tool call behind each child
// thread in one chat, for the reconnect snapshot. It is what the
// background-work pill's cancel button addresses, and threads has no
// spawned_by_tool_call_id column to read it from.
//
// w.thread (not tc.child_workflow_id) is the join key into the thread, for the
// same reason listSpawnChildrenForThreadSQL uses it: for a RESUMED spawn,
// child_workflow_id names the workflow executing THIS call — a fresh id each
// resumption — while w.thread is the pre-existing thread being resumed, which
// is the thread the UI actually shows.
//
// A resumed spawn yields SEVERAL rows for one child thread (one per
// resumption, observed up to 6). requested_at ASC is load-bearing: the caller
// folds these into a map, so ascending order leaves the most recent call as
// the surviving value — which is the one still executing and therefore the one
// a cancel must address.
//
// Deliberately narrow. The snapshot needs ~1 row per spawn, and a busy chat
// holds ~10k tool calls whose input jsonb is large; selecting tool_calls.* and
// filtering in Go would haul all of that over the wire on every page load.
// It reads idx_tool_calls_chat_spawn, partial on exactly this WHERE and in
// requested_at order, so it touches only this chat's spawn rows. Before that
// index it walked idx_tool_calls_child_workflow_id over every spawn of every
// chat and filtered on chat_id (prod: p95 807ms on a 270-spawn chat);
// TestSpawnToolCallIDsByChildThreadUsesChatSpawnIndex holds the plan.
const SpawnToolCallIDsByChildThreadSQL = `
SELECT
    w.thread AS child_thread_id,
    tc.id AS tool_call_id
FROM tool_calls tc
JOIN workflows w ON w.id = tc.child_workflow_id
WHERE tc.chat_id = ?0
  AND tc.child_workflow_id IS NOT NULL
ORDER BY tc.requested_at ASC
`

// SpawnToolCallIDsByChildThread maps child thread id -> the spawn tool call
// that started it, for one chat (SpawnToolCallIDsByChildThreadSQL). Rows
// arrive requested_at ASC, so overwriting leaves a resumed spawn's most recent
// call as the value: the one still executing, and the one a cancel must
// address.
func SpawnToolCallIDsByChildThread(ctx context.Context, db orm.Context, chatID string) (map[string]string, error) {
	if chatID == "" {
		return nil, fmt.Errorf("chat ID cannot be empty")
	}
	var rows []struct {
		ChildThreadID string `bun:"child_thread_id"`
		ToolCallID    string `bun:"tool_call_id"`
	}
	if err := db.Bun().NewRaw(SpawnToolCallIDsByChildThreadSQL, chatID).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("failed to list spawn tool call ids: %w", err)
	}
	byThread := make(map[string]string, len(rows))
	for _, row := range rows {
		if row.ChildThreadID == "" || row.ToolCallID == "" {
			continue
		}
		byThread[row.ChildThreadID] = row.ToolCallID
	}
	return byThread, nil
}

// listSpawnChildrenForThreadSQL: every spawn call a thread has issued, joined
// to the child's live workflow and thread rows. tool_calls.thread_id is the
// PARENT's thread — see listStrandedSpawnToolCallsSQL for the same join anchor
// — so this needs no new column. LEFT JOIN throughout: a child_workflow_id can
// be set before CreateWorkflowWithThread's activity has landed the
// workflow/thread rows (a narrow window right after dispatch), and a caller
// listing mid-race should see the call as pending rather than get an empty
// result.
//
// w.thread (not tc.child_workflow_id) is the join key into threads: for a
// RESUMED spawn (agent_id set), child_workflow_id names the workflow executing
// THIS call, which is a fresh id each resumption, while w.thread is the
// pre-existing thread being resumed — the one spawn_status/spawn_send must
// address. CreateWorkflowWithThread always sets Workflow.Thread to the child
// thread id, new or resumed, so this join is correct in both cases. Every
// joined column scans nullable: a missing/not-yet-created child produces NULLs.
//
// child_workflow_id is selected ALONGSIDE child_thread_id because for a
// resumed spawn they differ and both are needed: the thread is what a cancel
// signal names, while the workflow row id is what a status reconcile must
// CAS. Deriving either from the other is not possible — see spawn_stop.
//
// issuing_message_ordinal places the spawn in the parent's transcript. A chat
// BRANCHED from the parent inherits the parent's history only up to its fork
// point, so this is what decides which of the parent's spawns the branch
// inherited (ListInheritedSpawnChildren). messages.ordinal is per-thread, and
// the issuing message is always in tc.thread_id, so it compares directly with
// the fork point's ordinal. NULL when the call was recorded before its
// assistant message was finalized.
const listSpawnChildrenForThreadSQL = `
SELECT
    tc.id AS tool_call_id,
    tc.status AS tool_call_status,
    tc.input AS tool_input,
    tc.requested_at,
    tc.completed_at,
    tc.child_workflow_id,
    w.thread AS child_thread_id,
    w.state AS workflow_state,
    w.stop_reason AS workflow_stop_reason,
    w.completed_at AS workflow_completed_at,
    w.outcome AS workflow_outcome,
    t.title AS thread_title,
    m.ordinal AS issuing_message_ordinal
FROM tool_calls tc
LEFT JOIN workflows w ON w.id = tc.child_workflow_id
LEFT JOIN threads t ON t.id = w.thread
LEFT JOIN messages m ON m.id = tc.message_id
WHERE tc.tool_name = 'spawn'
  AND tc.thread_id = ?0
ORDER BY tc.requested_at ASC
`

// ListSpawnChildren returns every spawn call issued BY threadID, in request
// order (listSpawnChildrenForThreadSQL).
func ListSpawnChildren(ctx context.Context, db orm.Context, threadID string) ([]*core.SpawnChild, error) {
	if threadID == "" {
		return nil, fmt.Errorf("thread ID cannot be empty")
	}
	var rows []struct {
		ToolCallID            string          `bun:"tool_call_id"`
		ToolCallStatus        int32           `bun:"tool_call_status"`
		ToolInput             json.RawMessage `bun:"tool_input"`
		RequestedAt           time.Time       `bun:"requested_at"`
		CompletedAt           *time.Time      `bun:"completed_at"`
		ChildWorkflowID       *string         `bun:"child_workflow_id"`
		ChildThreadID         *string         `bun:"child_thread_id"`
		WorkflowState         *int32          `bun:"workflow_state"`
		WorkflowStopReason    *int32          `bun:"workflow_stop_reason"`
		WorkflowCompletedAt   *time.Time      `bun:"workflow_completed_at"`
		WorkflowOutcome       *string         `bun:"workflow_outcome"`
		ThreadTitle           *string         `bun:"thread_title"`
		IssuingMessageOrdinal *int64          `bun:"issuing_message_ordinal"`
	}
	if err := db.Bun().NewRaw(listSpawnChildrenForThreadSQL, threadID).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("failed to list spawn children: %w", err)
	}
	children := make([]*core.SpawnChild, 0, len(rows))
	for _, row := range rows {
		child := &core.SpawnChild{
			ToolCallID:            row.ToolCallID,
			ToolCallStatus:        row.ToolCallStatus,
			ToolInput:             []byte(row.ToolInput),
			RequestedAt:           row.RequestedAt,
			CompletedAt:           row.CompletedAt,
			ChildThreadID:         row.ChildThreadID,
			ChildWorkflowID:       row.ChildWorkflowID,
			WorkflowCompleted:     row.WorkflowCompletedAt,
			WorkflowOutcome:       row.WorkflowOutcome,
			ThreadTitle:           row.ThreadTitle,
			IssuingMessageOrdinal: row.IssuingMessageOrdinal,
		}
		// state and stop_reason arrive from the same LEFT JOIN, so either
		// both are present or the child's workflow row has not landed yet.
		if row.WorkflowState != nil {
			status := core.WorkflowStatus{State: core.WorkflowState(*row.WorkflowState)}
			if row.WorkflowStopReason != nil {
				status.StopReason = core.WorkflowStopReason(*row.WorkflowStopReason)
			}
			child.WorkflowStatus = &status
		}
		children = append(children, child)
	}
	return children, nil
}

// listLiveBackgroundSpawnsForWorkflowSQL: every background spawn issued
// anywhere inside one root execution that is still open — tool_calls.status =
// 6 (backgrounded) and no terminal report in its parent's mailbox. A background
// spawn is a goroutine inside the ROOT's Temporal execution — at every depth —
// so when that execution dies (the history-limit terminate is the case this
// exists for) these are exactly the spawns the coarse fresh restart must
// relaunch.
//
// Walks the workflow tree from the root: a spawn's child row carries the id of
// the workflow that ISSUED it as parent_id (the root for a top-level spawn, the
// spawning child's id for a nested one). Deliberately NOT filtered on the child
// rows' state: the reconciler's reap may already have marked them terminal,
// and that is an echo of the root dying, not of the child finishing. A spawn
// the stranded-spawn repair already closed has left status 6 and has a report,
// so it is not returned — its parent was told, and relaunching it would report
// twice. Ordered parents-before-children (depth), then by id, so a relaunch
// registers an issuing spawn before its own.
const listLiveBackgroundSpawnsForWorkflowSQL = `
WITH RECURSIVE tree AS (
    SELECT w.id, 0 AS depth FROM workflows w WHERE w.parent_id = ?0
    UNION ALL
    SELECT c.id, t.depth + 1 FROM workflows c JOIN tree t ON c.parent_id = t.id
)
SELECT tc.id AS tool_call_id,
       tc.thread_id AS parent_thread_id,
       tc.input AS tool_input,
       w.id AS child_workflow_id,
       w.thread AS child_thread_id,
       COALESCE(w.parent_id, '')::text AS issuing_workflow_id,
       t.depth::int AS depth
FROM tool_calls tc
JOIN workflows w ON w.id = tc.child_workflow_id
JOIN tree t ON t.id = w.id
WHERE tc.tool_name = 'spawn'
  AND tc.status = 6
  AND NOT EXISTS (
      SELECT 1 FROM agent_messages m
      WHERE m.chat_id = tc.chat_id AND m.tool_call_id = tc.id AND m.kind IN (2, 3, 4)
  )
ORDER BY t.depth ASC, tc.id ASC
`

// ListLiveBackgroundSpawns returns every background spawn issued anywhere in
// rootWorkflowID's execution that has not reported back, parents before
// children (listLiveBackgroundSpawnsForWorkflowSQL). A spawn with no parent
// thread on record is skipped: relaunching it would produce a report nobody
// can be addressed.
func ListLiveBackgroundSpawns(ctx context.Context, db orm.Context, rootWorkflowID string) ([]*core.LiveBackgroundSpawn, error) {
	if rootWorkflowID == "" {
		return nil, fmt.Errorf("root workflow ID cannot be empty")
	}
	var rows []struct {
		ToolCallID        string          `bun:"tool_call_id"`
		ParentThreadID    *string         `bun:"parent_thread_id"`
		ToolInput         json.RawMessage `bun:"tool_input"`
		ChildWorkflowID   string          `bun:"child_workflow_id"`
		ChildThreadID     string          `bun:"child_thread_id"`
		IssuingWorkflowID string          `bun:"issuing_workflow_id"`
		Depth             int             `bun:"depth"`
	}
	if err := db.Bun().NewRaw(listLiveBackgroundSpawnsForWorkflowSQL, rootWorkflowID).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("failed to list live background spawns: %w", err)
	}
	spawns := make([]*core.LiveBackgroundSpawn, 0, len(rows))
	for _, row := range rows {
		if row.ParentThreadID == nil || *row.ParentThreadID == "" {
			continue
		}
		spawns = append(spawns, &core.LiveBackgroundSpawn{
			ToolCallID:        row.ToolCallID,
			ParentThreadID:    *row.ParentThreadID,
			ToolInput:         []byte(row.ToolInput),
			ChildWorkflowID:   row.ChildWorkflowID,
			ChildThreadID:     row.ChildThreadID,
			IssuingWorkflowID: row.IssuingWorkflowID,
			Depth:             row.Depth,
		})
	}
	return spawns, nil
}

// latestSpawnRunForThreadSQL: the latest spawn run of the sub-agent on one
// thread — the spawn tool call that started it, joined to that run's workflow
// row, the thread, and the thread's own worktree. What a message needs to
// resume a sub-agent that stopped on a failure, read from durable rows alone,
// so it does not depend on the execution that saw it stop still being alive
// (see GetStoppedSpawnAgent).
//
// One thread can carry several runs: spawn(agent_id=...) resumes an agent as a
// new workflow row on the same thread, while a message resumes it on the row it
// stopped with. The newest row is the agent's current state; an older failure
// that was resumed since is history, not a stopped agent.
//
// spawn_depth counts the run's ancestors up its workflow tree: 1 for a spawn
// the root issued, 2 for one a top-level spawn issued, and so on. The walk is
// bounded so a malformed parent cycle cannot recurse forever.
const latestSpawnRunForThreadSQL = `
WITH RECURSIVE latest AS (
    SELECT w.id, w.parent_id
    FROM workflows w
    JOIN tool_calls tc ON tc.child_workflow_id = w.id AND tc.tool_name = 'spawn'
    WHERE w.chat_id = ?0 AND w.thread = ?1
    ORDER BY w.created_at DESC, w.id DESC
    LIMIT 1
), ancestors AS (
    SELECT p.id, p.parent_id, 1 AS depth
    FROM workflows p JOIN latest l ON p.id = l.parent_id
    UNION ALL
    SELECT p.id, p.parent_id, a.depth + 1
    FROM workflows p JOIN ancestors a ON p.id = a.parent_id
    WHERE a.depth < 64
)
SELECT tc.id AS tool_call_id,
       COALESCE(tc.thread_id, '')::text AS parent_thread_id,
       tc.input AS tool_input,
       w.id AS child_workflow_id,
       COALESCE(w.parent_id, '')::text AS issuing_workflow_id,
       w.state AS workflow_state,
       w.stop_reason AS workflow_stop_reason,
       t.status AS thread_status,
       t.origin AS thread_origin,
       COALESCE(wt.path, '')::text AS worktree_path,
       (SELECT COALESCE(MAX(a.depth), 0) FROM ancestors a)::int AS spawn_depth
FROM latest l
JOIN workflows w ON w.id = l.id
JOIN tool_calls tc ON tc.child_workflow_id = w.id AND tc.tool_name = 'spawn'
JOIN threads t ON t.id = w.thread
LEFT JOIN worktrees wt ON wt.id = t.worktree_id AND wt.deleted_at IS NULL
ORDER BY tc.requested_at DESC
LIMIT 1
`

// LatestSpawnRunForThread is the latest spawn run of the sub-agent on
// threadID in chatID (latestSpawnRunForThreadSQL), or nil when the thread has
// none.
func LatestSpawnRunForThread(ctx context.Context, db orm.Context, chatID, threadID string) (*core.SpawnRun, error) {
	var rows []struct {
		ToolCallID         string            `bun:"tool_call_id"`
		ParentThreadID     string            `bun:"parent_thread_id"`
		ToolInput          json.RawMessage   `bun:"tool_input"`
		ChildWorkflowID    string            `bun:"child_workflow_id"`
		IssuingWorkflowID  string            `bun:"issuing_workflow_id"`
		WorkflowState      int32             `bun:"workflow_state"`
		WorkflowStopReason int32             `bun:"workflow_stop_reason"`
		ThreadStatus       core.ThreadStatus `bun:"thread_status"`
		ThreadOrigin       string            `bun:"thread_origin"`
		WorktreePath       string            `bun:"worktree_path"`
		SpawnDepth         int               `bun:"spawn_depth"`
	}
	if err := db.Bun().NewRaw(latestSpawnRunForThreadSQL, chatID, threadID).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("failed to read the latest spawn run of thread %s: %w", threadID, err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	row := rows[0]
	return &core.SpawnRun{
		ToolCallID:        row.ToolCallID,
		ParentThreadID:    row.ParentThreadID,
		ToolInput:         []byte(row.ToolInput),
		ChildWorkflowID:   row.ChildWorkflowID,
		IssuingWorkflowID: row.IssuingWorkflowID,
		WorkflowStatus: core.WorkflowStatus{
			State:      core.WorkflowState(row.WorkflowState),
			StopReason: core.WorkflowStopReason(row.WorkflowStopReason),
		},
		ThreadStatus: row.ThreadStatus,
		ThreadOrigin: core.ThreadOrigin(row.ThreadOrigin),
		WorktreePath: row.WorktreePath,
		SpawnDepth:   row.SpawnDepth,
	}, nil
}

// ListStoppedSpawnRecords reads all failed latest spawn runs, ancestry and
// report-slot counters in one round trip. Ranking happens before status
// filtering, so an old failure behind a completed/resumed run is not revived.
func ListStoppedSpawnRecords(ctx context.Context, db orm.Context, chatID string) ([]core.StoppedSpawnRecord, error) {
	var records []core.StoppedSpawnRecord
	err := db.Bun().NewRaw(`WITH RECURSIVE latest AS (
        SELECT DISTINCT ON (w.thread) w.id, w.thread, w.parent_id, w.state, w.stop_reason, w.created_at
        FROM workflows w
        WHERE w.chat_id = ?0
          AND EXISTS (SELECT 1 FROM tool_calls tc WHERE tc.child_workflow_id = w.id AND tc.tool_name = 'spawn')
        ORDER BY w.thread, w.created_at DESC, w.id DESC
    ), failed AS (
        SELECT l.id, l.thread, l.parent_id FROM latest l JOIN threads t ON t.id = l.thread
        WHERE l.state = 3 AND l.stop_reason = 2 AND t.status = 4 AND t.origin = 'spawn'
    ), ancestors AS (
        SELECT f.id AS child, p.id, p.parent_id, 1 AS depth FROM failed f JOIN workflows p ON p.id = f.parent_id
        UNION ALL
        SELECT a.child, p.id, p.parent_id, a.depth + 1 FROM ancestors a JOIN workflows p ON p.id = a.parent_id WHERE a.depth < 64
    )
    SELECT tc.id AS tool_call_id, tc.thread_id AS parent_thread_id, tc.input::text AS tool_input,
           f.thread AS child_thread_id, f.id AS child_workflow_id, f.parent_id AS issuing_workflow_id,
           COALESCE((SELECT MAX(depth) FROM ancestors a WHERE a.child = f.id), 0)::int AS spawn_depth,
           COALESCE(wt.path, '') AS worktree_path,
           COALESCE((SELECT MAX(substring(am.tool_call_id FROM length(tc.id) + 9)::int)
                     FROM agent_messages am WHERE am.chat_id = ?0 AND am.kind IN (2,3,4)
                       AND starts_with(am.tool_call_id, tc.id || '#resume-')
                       AND substring(am.tool_call_id FROM length(tc.id) + 9) ~ '^[0-9]+$'), 0)::int AS resumes,
           COALESCE((SELECT am.body FROM agent_messages am
                     WHERE am.chat_id = ?0 AND am.kind = 4 AND NOT am.synthesized
                       AND (am.tool_call_id = tc.id OR starts_with(am.tool_call_id, tc.id || '#resume-'))
                     ORDER BY am.created_at DESC, am.id DESC LIMIT 1), '') AS last_failure
    FROM failed f JOIN threads t ON t.id = f.thread
    JOIN LATERAL (SELECT tc.id,tc.thread_id,tc.input FROM tool_calls tc WHERE tc.child_workflow_id=f.id AND tc.tool_name='spawn' ORDER BY tc.requested_at DESC LIMIT 1) tc ON true
    LEFT JOIN worktrees wt ON wt.id=t.worktree_id AND wt.deleted_at IS NULL
    WHERE tc.thread_id IS NOT NULL
    ORDER BY spawn_depth, f.thread`, chatID).Scan(ctx, &records)
	return records, err
}

// LatestSpawnFailureReport is the body of the latest real failure report a
// spawn's runs have written in chatID, under its own slot (toolCallID) or a
// resumed run's (toolCallID#resume-N); "" when it has none. A reconciler's
// synthesized placeholder is not one: no run wrote it.
func LatestSpawnFailureReport(ctx context.Context, db orm.Context, chatID, toolCallID string) (string, error) {
	var bodies []string
	err := db.Bun().NewSelect().Model((*AgentMessage)(nil)).
		ColumnExpr("body").
		Where("chat_id = ?", chatID).
		Where("kind = 4").
		Where("NOT synthesized").
		Where("(tool_call_id = ? OR starts_with(tool_call_id, ?))", toolCallID, toolCallID+"#resume-").
		OrderExpr("created_at DESC, id DESC").
		Limit(1).
		Scan(ctx, &bodies)
	if err != nil {
		return "", fmt.Errorf("failed to read the latest failure report of %s: %w", toolCallID, err)
	}
	if len(bodies) == 0 {
		return "", nil
	}
	return bodies[0], nil
}

// SpawnResumeReportIDs is the report slots a spawn's resumed runs have
// written in chatID: the terminal mailbox reports whose id starts with
// slotPrefix (<tool_call_id>#resume-, see runtime.SpawnHandoff.ReportID). The
// next resume numbers its slot past the highest: a slot already holding a
// report drops a second one as a duplicate
// (idx_agent_messages_one_terminal_report_per_chat_spawn).
func SpawnResumeReportIDs(ctx context.Context, db orm.Context, chatID, slotPrefix string) ([]string, error) {
	var ids []string
	err := db.Bun().NewSelect().Model((*AgentMessage)(nil)).
		ColumnExpr("tool_call_id").
		Where("chat_id = ?", chatID).
		Where("kind IN (2, 3, 4)").
		Where("starts_with(tool_call_id, ?)", slotPrefix).
		Scan(ctx, &ids)
	if err != nil {
		return nil, fmt.Errorf("failed to list the resume reports of %s: %w", slotPrefix, err)
	}
	return ids, nil
}

// ThreadReadOutsideText reports whether threadID, in chatID, has called any of
// toolNames or any dynamically named MCP tool. All MCP output is conservatively
// outside text, regardless of the server or tool name. It answers from
// idx_tool_calls_chat and stops at the first match; memory writes are rare
// enough that a chat's full scan on a miss is acceptable.
func ThreadReadOutsideText(ctx context.Context, db orm.Context, chatID, threadID string, toolNames []string) (bool, error) {
	if chatID == "" || threadID == "" {
		return false, nil
	}
	var found bool
	err := db.Bun().NewRaw(`SELECT EXISTS (SELECT 1 FROM tool_calls WHERE chat_id = ?0 AND thread_id = ?1 AND (tool_name = ANY(?2::text[]) OR starts_with(tool_name, 'mcp__')))`,
		chatID, threadID, pgdialect.Array(toolNames)).Scan(ctx, &found)
	if err != nil {
		return false, fmt.Errorf("failed to read the tools thread %s called: %w", threadID, err)
	}
	return found, nil
}

// ListFileTouches is every path threadID, in chatID, has viewed, written,
// edited or moved code in, with the last time it did (core.FileTouch). Only a call that
// succeeded counts. Every call counts from its start: a change after the file
// operation but before completion may not have been seen, including on a copy's
// unchanged source. It reads the thread's calls through idx_tool_calls_thread_id.
func ListFileTouches(ctx context.Context, db orm.Context, chatID, threadID string) ([]core.FileTouch, error) {
	if chatID == "" || threadID == "" {
		return nil, nil
	}
	var touches []core.FileTouch
	err := db.Bun().NewRaw(`
SELECT file.path,
       COALESCE(input->>'repo', '') AS repo,
       EXISTS (SELECT 1 FROM chat_projects WHERE chat_id = ?0) AS several_projects,
       MAX(started_at) AS at
FROM tool_calls,
     LATERAL (VALUES (input->>'file_path'), (input->>'source_file'), (input->>'target_file')) AS file (path)
WHERE chat_id = ?0 AND thread_id = ?1 AND status = ?2
  AND tool_name IN ('view', 'write', 'edit', 'move_code')
  AND file.path <> '' AND started_at IS NOT NULL
GROUP BY 1, 2`, chatID, threadID, int32(core.ToolCallStatusCompleted)).Scan(ctx, &touches)
	if err != nil {
		return nil, fmt.Errorf("failed to list the files thread %s read or wrote: %w", threadID, err)
	}
	return touches, nil
}

// jsonbArg is a jsonb parameter: NULL for nil input (still streaming), the
// document's text otherwise.
func jsonbArg(doc []byte) any {
	if doc == nil {
		return nil
	}
	return string(doc)
}

func toolCalls(rows []*ToolCall, err error) ([]*core.ToolCall, error) {
	if err != nil {
		return nil, err
	}
	return toolCallsFromRows(rows), nil
}

func toolCallsFromRows(rows []*ToolCall) []*core.ToolCall {
	out := make([]*core.ToolCall, len(rows))
	for i, row := range rows {
		out[i] = toolCallFromRow(row)
	}
	return out
}

func toolCallFromRow(row *ToolCall) *core.ToolCall {
	var input []byte
	if row.Input != nil {
		input = []byte(row.Input)
	}
	return &core.ToolCall{
		ID:                  row.ID,
		ChatID:              row.ChatID,
		ThreadID:            row.ThreadID,
		MessageID:           row.MessageID,
		ToolName:            row.ToolName,
		Input:               input,
		Status:              row.Status,
		ErrorMessage:        row.ErrorMessage,
		ChildWorkflowID:     row.ChildWorkflowID,
		BackgroundProcessID: row.BackgroundProcessID,
		DaemonID:            row.DaemonID,
		RequestedAt:         row.RequestedAt,
		StartedAt:           row.StartedAt,
		CompletedAt:         row.CompletedAt,
		CreatedAt:           row.CreatedAt,
		UpdatedAt:           row.UpdatedAt,
		CPUMs:               row.CPUMs,
		PeakMemoryBytes:     row.PeakMemoryBytes,
		WrittenBytes:        row.WrittenBytes,
	}
}

// ToolCallExtra carries fields on ToolCall that are NOT columns — computed
// values, transient state, anything derived rather than stored. ToolCall is
// embedded on ToolCallExtra (see tool_call_orm.go), so a field added here is a field on
// every ToolCall value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type ToolCallExtra struct {
}

// maxBranchAncestry bounds the walk up a chain of branches-of-branches. Each
// hop is a user action, so real chains are a handful deep; the bound exists
// only so corrupt parent links cannot loop or run away.
const maxBranchAncestry = 32

// ListInheritedSpawnChildren returns the sub-agents threadID inherited by
// being a branch (or a branch of a branch) of the conversations that spawned
// them — every spawn an ancestor issued at or before the point the branch was
// taken — nearest ancestor first.
//
// Only chat-crossing forks count. A spawned agent running in fork thread mode
// is also an origin=fork thread, with the spawner as its parent, and it must
// not mistake its siblings for children of its own; what makes a fork a
// BRANCH is that it crossed into another chat, the same test ListBranches
// applies.
//
// A thread that is not a branch returns nil: the common case costs one
// primary-key read.
func ListInheritedSpawnChildren(ctx context.Context, db orm.Context, threadID string) ([]*core.InheritedSpawnChild, error) {
	if threadID == "" {
		return nil, fmt.Errorf("thread ID cannot be empty")
	}

	var inherited []*core.InheritedSpawnChild
	current := threadID
	for hop := 0; hop < maxBranchAncestry; hop++ {
		thread, parentChatID, err := GetThreadWithParent(ctx, db, current)
		if err != nil {
			return nil, fmt.Errorf("failed to load thread %s: %w", current, err)
		}
		isBranch := thread.Origin == core.ThreadOriginFork &&
			thread.ParentThreadID != nil && *thread.ParentThreadID != current &&
			parentChatID != nil && *parentChatID != thread.ChatID
		if !isBranch || thread.ForkAtMessageID == nil {
			// Not a branch, or a branch that inherited nothing (its parent
			// had no messages yet) — and so nothing from further up either.
			return inherited, nil
		}
		if err := RequireInheritable(ctx, db, thread.ChatID, *parentChatID); err != nil {
			return nil, err
		}

		forkPoint, err := getMessageOrNotFound(ctx, db, *thread.ForkAtMessageID)
		if err != nil {
			return nil, fmt.Errorf("failed to load fork point %s of thread %s: %w", *thread.ForkAtMessageID, current, err)
		}
		sourceThreadID := *thread.ParentThreadID
		children, err := ListSpawnChildren(ctx, db, sourceThreadID)
		if err != nil {
			return nil, err
		}
		// The title only makes a refusal friendlier; a failed read must not
		// cost the caller the listing.
		sourceChatTitle := ""
		if chat, chatErr := GetChat(ctx, db, *parentChatID); chatErr == nil && chat != nil {
			sourceChatTitle = chat.Title
		}
		for _, child := range children {
			if !spawnedAtOrBefore(child, forkPoint) {
				continue
			}
			inherited = append(inherited, &core.InheritedSpawnChild{
				SpawnChild:      *child,
				SourceThreadID:  sourceThreadID,
				SourceChatID:    *parentChatID,
				SourceChatTitle: sourceChatTitle,
			})
		}
		// The next hop's cutoff is the parent's OWN fork point: the branch
		// sees everything its parent inherited, which is all of the
		// grandparent up to where the parent was branched.
		current = sourceThreadID
	}
	return inherited, nil
}

// spawnedAtOrBefore reports whether child's spawn call is part of the history
// up to and including forkPoint, i.e. in the branch's inherited transcript.
func spawnedAtOrBefore(child *core.SpawnChild, forkPoint *core.Message) bool {
	if child.IssuingMessageOrdinal != nil {
		return *child.IssuingMessageOrdinal <= forkPoint.Ordinal
	}
	// No issuing message on record: fall back to time, which is coarser but
	// errs the same way the transcript does — a call made before the fork
	// point was written is one the branch can see.
	return !child.RequestedAt.After(forkPoint.CreatedAt)
}

// resumeSlotSeparator joins a spawn's tool call id to the number of a resumed
// run's report slot. runtime.resumeStoppedSpawn writes the slots; this reads
// them back.
const resumeSlotSeparator = "#resume-"

// GetStoppedSpawnAgent returns the sub-agent on threadID if it stopped on a
// failure, and nil, nil if it did not: no such sub-agent in chatID, or one
// that is running, completed, or was stopped by the user.
//
// "Stopped on a failure" is the agent's thread AND its latest spawn run both
// recorded failed. That is the durable form of what the workflow keeps in
// memory as a stopped spawn (runtime.ChildWorkflowTracker.stoppedSpawns), so a
// message can resume the agent from any execution of the chat — a successor
// after the run that saw it stop has completed, a fresh restart of a run that
// died, or a chat whose agent stopped before the run kept such a record at
// all.
func GetStoppedSpawnAgent(ctx context.Context, db orm.Context, chatID, threadID string) (*core.StoppedSpawnAgent, error) {
	if chatID == "" || threadID == "" {
		return nil, fmt.Errorf("chat ID and thread ID are required")
	}
	run, err := LatestSpawnRunForThread(ctx, db, chatID, threadID)
	if err != nil || run == nil {
		return nil, err
	}
	stopped := run.ThreadOrigin == core.ThreadOriginSpawn &&
		run.ThreadStatus == core.ThreadStatusFailed &&
		run.WorkflowStatus.State == core.WorkflowStateStopped &&
		run.WorkflowStatus.StopReason == core.StopReasonFailed
	if !stopped || run.ParentThreadID == "" {
		return nil, nil
	}

	slot := run.ToolCallID + resumeSlotSeparator
	slots, err := SpawnResumeReportIDs(ctx, db, chatID, slot)
	if err != nil {
		return nil, err
	}
	resumes := 0
	for _, id := range slots {
		n, convErr := strconv.Atoi(strings.TrimPrefix(id, slot))
		if convErr == nil && n > resumes {
			resumes = n
		}
	}
	lastFailure, err := LatestSpawnFailureReport(ctx, db, chatID, run.ToolCallID)
	if err != nil {
		return nil, err
	}

	return &core.StoppedSpawnAgent{
		ToolCallID:        run.ToolCallID,
		ParentThreadID:    run.ParentThreadID,
		ToolInput:         string(run.ToolInput),
		ChildThreadID:     threadID,
		ChildWorkflowID:   run.ChildWorkflowID,
		IssuingWorkflowID: run.IssuingWorkflowID,
		SpawnDepth:        run.SpawnDepth,
		WorktreePath:      run.WorktreePath,
		Resumes:           resumes,
		LastFailure:       core.FailureReportDigest(lastFailure),
	}, nil
}

// ListStoppedSpawnAgents lists only the latest failed spawn per thread.
// Completed and user-cancelled agents are never resurrected by chat resume.
func ListStoppedSpawnAgents(ctx context.Context, db orm.Context, chatID string) ([]*core.StoppedSpawnAgent, error) {
	rows, err := ListStoppedSpawnRecords(ctx, db, chatID)
	if err != nil {
		return nil, err
	}
	agents := make([]*core.StoppedSpawnAgent, 0, len(rows))
	for _, row := range rows {
		agents = append(agents, &core.StoppedSpawnAgent{
			ToolCallID: row.ToolCallID, ParentThreadID: row.ParentThreadID, ToolInput: row.ToolInput,
			ChildThreadID: row.ChildThreadID, ChildWorkflowID: row.ChildWorkflowID,
			IssuingWorkflowID: row.IssuingWorkflowID, SpawnDepth: row.SpawnDepth,
			WorktreePath: row.WorktreePath, Resumes: row.Resumes,
			LastFailure: core.FailureReportDigest(row.LastFailure),
		})
	}
	return agents, nil
}

// getMessageOrNotFound is FindMessage with a miss as svcerr.NotFound, for a
// caller that dereferences a known id (the fork point of a branch).
func getMessageOrNotFound(ctx context.Context, db orm.Context, id string) (*core.Message, error) {
	msg, err := FindMessage(ctx, db, id)
	if err != nil {
		return nil, fmt.Errorf("failed to get message: %w", err)
	}
	if msg == nil {
		return nil, fmt.Errorf("%w: %s", svcerr.NotFound("message"), id)
	}
	return msg, nil
}
