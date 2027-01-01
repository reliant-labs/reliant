// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// The workflows queries: the forge-ORM port of internal/db's workflow store
// (P5b lane L2, internal/db/SCHEMA.md "Porting onto the forge ORM"). Every
// function takes (ctx, orm.Context) like the generated delegates, joins the
// transaction ctx carries, and speaks core types: rows are mapped at this
// boundary and no Workflow row leaves the package.
//
// By-key reads are the generated delegates. Lists are the bun builder rather
// than ListWorkflow: the generated List caps a call with no limit at 10 000
// rows, and these reads were unbounded. The recursive cascades are NewRaw, so
// a reviewer reads the SQL they run.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// InsertWorkflowIfAbsent writes w, doing nothing when its id already exists.
// Inline and loop child workflows reuse their parent's id, so the conflict is
// the expected idempotent path. DO NOTHING raises no error, so it never
// aborts the surrounding transaction the way a duplicate-key violation
// (SQLSTATE 25P02) would.
//
// It writes the columns a new run has: the outcome, the worker stamps, the
// failed-start stamp and the workflow source (RecordWorkflowSource) start
// NULL whatever w carries.
func InsertWorkflowIfAbsent(ctx context.Context, db orm.Context, w *core.Workflow) error {
	state := w.Status.State
	row := &Workflow{
		ID:              w.ID,
		ParentID:        w.ParentID,
		ChatID:          w.ChatID,
		WorkflowName:    w.WorkflowName,
		Thread:          w.Thread,
		State:           &state,
		StopReason:      w.Status.StopReason,
		SpawnedByNodeID: w.SpawnedByNodeID,
		LoopIteration:   w.LoopIteration,
		CreatedAt:       w.CreatedAt,
		CompletedAt:     w.CompletedAt,
		OwnerUserID:     w.OwnerUserID,
		// nil: the run inherits its chat's end user on insert
		// (workflows_inherit_chat_org), as it inherits its org.
		EndUserID: w.EndUserID,
	}
	_, err := db.Bun().NewInsert().Model(row).
		ExcludeColumn(WorkflowFieldOutcome, WorkflowFieldWorkerStartedAt, WorkflowFieldWorkerStoppedAt, WorkflowFieldStartFailedAt, WorkflowFieldFailureDetail, WorkflowFieldRunOutcome, WorkflowFieldWorkflowSourceJSON).
		On("CONFLICT (id) DO NOTHING").
		Returning("NULL").
		Exec(ctx)
	// A new run in a project scheduled for deletion is refused
	// (project_schedule.go).
	return projectDeletedError(err)
}

// StartCompactionWorkflow records that w, a chat's compaction, is about to
// start: pending, on w's thread. The chat's compactions share one id
// (core.CompactionWorkflowID), so from the second on it takes over the row of
// the one before, with nothing left of how that one ended.
//
// Pending, not active: until the start lands, Temporal still answers for the
// id with the run before, and the reconciler, which compares active rows with
// Temporal, would end this one as that run ended.
func StartCompactionWorkflow(ctx context.Context, db orm.Context, w *core.Workflow) error {
	if err := InsertWorkflowIfAbsent(ctx, db, w); err != nil {
		return err
	}
	res, err := setWorkflowStatus(db.Bun().NewUpdate().Model((*Workflow)(nil)), core.Pending()).
		Set("thread = ?", w.Thread).
		Set("created_at = ?", w.CreatedAt).
		Set("outcome = NULL").
		Set("start_failed_at = NULL").
		Where("id = ?", w.ID).
		Where("chat_id = ?", w.ChatID).
		Exec(ctx)
	return requireOneRow(res, err, "workflow")
}

// LoadWorkflow reads one workflow by id.
func LoadWorkflow(ctx context.Context, db orm.Context, id string) (*core.Workflow, error) {
	row, err := GetWorkflowByID(ctx, db, id)
	if err != nil {
		if svcerr.IsNotFound(err) {
			return nil, fmt.Errorf("%w: %s", svcerr.NotFound("workflow"), id)
		}
		return nil, err
	}
	return workflowToCore(row), nil
}

// FindWorkflowByThread is the workflow of a chat's thread, or nil when there
// is none. A compaction of the thread is not its workflow: it names the thread
// it summarizes, and does not run it.
func FindWorkflowByThread(ctx context.Context, db orm.Context, chatID, thread string) (*core.Workflow, error) {
	row := new(Workflow)
	err := db.Bun().NewSelect().Model(row).
		Where("chat_id = ?", chatID).
		Where("thread = ?", thread).
		Where("workflow_name <> ?", core.CompactWorkflowName).
		Limit(1).
		Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return workflowToCore(row), nil
}

// ListChatWorkflows is every workflow of a chat, oldest first.
func ListChatWorkflows(ctx context.Context, db orm.Context, chatID string) ([]*core.Workflow, error) {
	return selectWorkflows(ctx, db, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("chat_id = ?", chatID).Order("created_at ASC")
	})
}

// ListChildWorkflows is every direct child of a workflow, oldest first.
func ListChildWorkflows(ctx context.Context, db orm.Context, parentID string) ([]*core.Workflow, error) {
	return selectWorkflows(ctx, db, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("parent_id = ?", parentID).Order("created_at ASC")
	})
}

// ListRootWorkflows is a chat's root workflows, newest first.
func ListRootWorkflows(ctx context.Context, db orm.Context, chatID string) ([]*core.Workflow, error) {
	return selectWorkflows(ctx, db, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("chat_id = ?", chatID).Where("parent_id IS NULL").Order("created_at DESC")
	})
}

// recentlyEndedRun is how long after its row was marked ended a run may still
// be executing: the write of that very row is retried for up to ten minutes
// (the runtime's terminalStatusDeadline), and what follows it takes seconds.
const recentlyEndedRun = 15 * time.Minute

// ListOpenAccountRuns lists the runs that have not ended (pending, active or
// paused) in the chats that deleting userID's account removes: their own, and
// every chat in a project of theirs, which goes with the project whoever owns
// it. It lists each chat's own run and its compaction. A sub-agent runs inside
// its chat's run, so it is not listed.
//
// A run that ended a moment ago is listed too. Its row says so before its
// execution has closed, and a run woken in its last moments goes on as a new
// one under the same id, whose row reads ended until it starts. Only Temporal
// knows, and the caller ends each run there. An older row that is wrong about
// its execution is not found here (internal/purgedruns ends that one).
//
// The runs that have not ended come first. A caller that runs out of time and
// asks again therefore gets further: a run it ended is listed behind those.
//
// It starts from the runs, not from the account's chats: few runs are open at
// any time, and an account may have any number of chats. The recently ended
// ones have no index and are found by reading the table once.
func ListOpenAccountRuns(ctx context.Context, db orm.Context, userID string) ([]core.OpenRun, error) {
	var runs []core.OpenRun
	if err := db.Bun().NewRaw(`WITH open AS MATERIALIZED (
    SELECT id, chat_id, true AS live FROM workflows
    WHERE parent_id IS NULL AND (state IN (?1, ?2) OR (state = ?3 AND stop_reason = ?4))
    UNION
    SELECT id, chat_id, false AS live FROM workflows
    WHERE parent_id IS NULL AND completed_at > now() - make_interval(secs => ?5))
SELECT o.chat_id, o.id AS workflow_id
FROM open o JOIN chats c ON c.id = o.chat_id
WHERE c.user_id = ?0
   OR EXISTS (SELECT 1 FROM projects p WHERE p.id = c.project_id AND p.user_id = ?0)
GROUP BY o.chat_id, o.id
ORDER BY bool_or(o.live) DESC, o.id`, userID, core.Pending().State, core.Active().State, core.Paused().State, core.Paused().StopReason,
		recentlyEndedRun.Seconds()).Scan(ctx, &runs); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("list the account's open runs: %w", err)
	}
	return runs, nil
}

// ListPurgedWorkflowIDs is those of ids that a deletion recorded
// (purged_workflows) and that have no row now. An id can be created again after
// its deletion; its row then says that the run is wanted.
func ListPurgedWorkflowIDs(ctx context.Context, db orm.Context, ids []string) ([]string, error) {
	var purged []string
	if err := db.Bun().NewRaw(`SELECT p.workflow_id FROM purged_workflows p
WHERE p.workflow_id = ANY(?0::text[])
  AND NOT EXISTS (SELECT 1 FROM workflows w WHERE w.id = p.workflow_id)
ORDER BY p.workflow_id`, pgdialect.Array(ids)).Scan(ctx, &purged); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("list the deleted runs: %w", err)
	}
	return purged, nil
}

// ListWorkflowsByStatus is every workflow at one lifecycle, oldest first:
// startup recovery restarts workers for the active ones.
func ListWorkflowsByStatus(ctx context.Context, db orm.Context, status core.WorkflowStatus) ([]*core.Workflow, error) {
	return selectWorkflows(ctx, db, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("state = ?", status.State).Where("stop_reason = ?", status.StopReason).Order("created_at ASC")
	})
}

func selectWorkflows(ctx context.Context, db orm.Context, apply func(*bun.SelectQuery) *bun.SelectQuery) ([]*core.Workflow, error) {
	var rows []*Workflow
	// The workflow source is read on its own (GetWorkflowSourceJSON), never
	// with a list.
	if err := apply(db.Bun().NewSelect().Model(&rows).ExcludeColumn(WorkflowFieldWorkflowSourceJSON)).Scan(ctx); err != nil {
		return nil, err
	}
	out := make([]*core.Workflow, len(rows))
	for i, row := range rows {
		out[i] = workflowToCore(row)
	}
	return out, nil
}

// RunInputState is a run's root row and whether its chat waits for a person.
type RunInputState struct {
	RunID      string `bun:"run_id"`
	ChatID     string `bun:"chat_id"`
	State      int32  `bun:"state"`
	StopReason int32  `bun:"stop_reason"`
	// ChatWaiting is true while some thread of the chat waits for an answer
	// or an approval that can still be given.
	ChatWaiting bool `bun:"chat_waiting"`
}

// listRunInputStatesSQL reads runs by id. A chat waits for what
// pending_input_gates calls live: a blocking question or an approval whose
// asking run has not ended. An async question blocks nothing, and neither
// does a card that waits on no run (InformationalApprovalSQL, a capability
// grant). The chat is an outer reference inside EXISTS, which Postgres pushes
// into the view, so only that chat's pending rows are read.
const listRunInputStatesSQL = `
SELECT w.id AS run_id, w.chat_id, w.state, w.stop_reason,
    EXISTS (
        SELECT 1 FROM pending_input_gates g
        LEFT JOIN approvals a ON g.kind = 'approval' AND a.id = g.id
        WHERE g.chat_id = w.chat_id AND g.live
          AND (a.id IS NULL OR NOT (` + InformationalApprovalSQL + `
              OR COALESCE(a.metadata, '') LIKE '%"kind":"` + core.ApprovalKindPipelineCapabilityGrant + `"%'))
    ) AS chat_waiting
FROM workflows w
WHERE w.id IN (?0)`

// ListRunInputStates reads the runs of runIDs that exist, in one query. It
// applies no access rule: the caller names only runs its viewer may read.
func ListRunInputStates(ctx context.Context, db orm.Context, runIDs []string) ([]RunInputState, error) {
	if len(runIDs) == 0 {
		return nil, nil
	}
	var out []RunInputState
	if err := db.Bun().NewRaw(listRunInputStatesSQL, bun.List(runIDs)).Scan(ctx, &out); err != nil {
		return nil, fmt.Errorf("read run input states: %w", err)
	}
	return out, nil
}

// rootWorkflowStatusSQL is a chat's effective lifecycle: ACTIVE if ANY real
// workflow (root or child) is active, STOPPED/PAUSED if any is paused and
// none active, otherwise the newest root's own lifecycle. Every workflows row
// is a real execution: thread lifecycle lives on threads.status. How a
// compaction ended is not how the chat did, so its row comes last.
const rootWorkflowStatusSQL = `
SELECT
    w.chat_id,
    CASE
        WHEN EXISTS (
            SELECT 1 FROM workflows w3
            WHERE w3.chat_id = w.chat_id
              AND w3.state = 2
        ) THEN 2
        WHEN EXISTS (
            SELECT 1 FROM workflows w4
            WHERE w4.chat_id = w.chat_id
              AND w4.state = 3 AND w4.stop_reason = 3
        ) THEN 3
        ELSE w.state
    END AS state,
    CASE
        WHEN EXISTS (
            SELECT 1 FROM workflows w3
            WHERE w3.chat_id = w.chat_id
              AND w3.state = 2
        ) THEN 0
        WHEN EXISTS (
            SELECT 1 FROM workflows w4
            WHERE w4.chat_id = w.chat_id
              AND w4.state = 3 AND w4.stop_reason = 3
        ) THEN 3
        ELSE w.stop_reason
    END AS stop_reason
FROM workflows w
WHERE w.parent_id IS NULL
  AND w.chat_id = ?0
ORDER BY (w.workflow_name = '` + core.CompactWorkflowName + `'), w.created_at DESC
LIMIT 1`

// rootWorkflowNamesBatch bounds the ids one RootWorkflowNamesInOrg query
// binds; a longer list is read in batches.
const rootWorkflowNamesBatch = 1000

// RootWorkflowNamesInOrg is the workflow name of each id in runIDs that is a
// ROOT run (no parent) belonging to orgID: Engine's usage view groups a
// run's spend under its workflow. An id that is not one (another org's run,
// a child run, a deleted run, no run at all) is absent from the map, so a
// caller never learns anything of a run outside orgID. An empty orgID
// matches nothing.
func RootWorkflowNamesInOrg(ctx context.Context, db orm.Context, orgID string, runIDs []string) (map[string]string, error) {
	out := make(map[string]string, len(runIDs))
	if orgID == "" {
		return out, nil
	}
	for start := 0; start < len(runIDs); start += rootWorkflowNamesBatch {
		batch := runIDs[start:min(start+rootWorkflowNamesBatch, len(runIDs))]
		var rows []struct {
			ID           string `bun:"id"`
			WorkflowName string `bun:"workflow_name"`
		}
		err := db.Bun().NewSelect().
			TableExpr(WorkflowTableName).
			Column(WorkflowFieldID, WorkflowFieldWorkflowName).
			Where("id = ANY(?::text[])", pgdialect.Array(batch)).
			Where("org_id = ?", orgID).
			Where("parent_id IS NULL").
			Scan(ctx, &rows)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			out[r.ID] = r.WorkflowName
		}
	}
	return out, nil
}

// RootWorkflowStatusForChats is the effective lifecycle of each chat that
// has a root workflow; a chat with none is absent from the map.
func RootWorkflowStatusForChats(ctx context.Context, db orm.Context, chatIDs []string) (map[string]core.WorkflowStatus, error) {
	result := make(map[string]core.WorkflowStatus, len(chatIDs))
	for _, chatID := range chatIDs {
		var row struct {
			ChatID     string                  `bun:"chat_id"`
			State      core.WorkflowState      `bun:"state"`
			StopReason core.WorkflowStopReason `bun:"stop_reason"`
		}
		err := db.Bun().NewRaw(rootWorkflowStatusSQL, chatID).Scan(ctx, &row)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		result[row.ChatID] = core.WorkflowStatus{State: row.State, StopReason: row.StopReason}
	}
	return result, nil
}

// setWorkflowStatus writes a lifecycle with its completed_at rule:
// stopped for good (any reason but paused) stamps it, active or pending
// clears it, and stopped-but-paused leaves it alone — the run has not ended.
func setWorkflowStatus(q *bun.UpdateQuery, status core.WorkflowStatus) *bun.UpdateQuery {
	return q.
		Set("state = ?", status.State).
		Set("stop_reason = ?", status.StopReason).
		Set(`completed_at = CASE
        WHEN ?0 = 3 AND ?1 <> 3 THEN NOW()
        WHEN ?0 IN (1, 2) THEN NULL
        ELSE completed_at
    END`, status.State, status.StopReason).
		// A row that is live again belongs to a new run of the chat (its
		// root workflow id is reused), which has not failed: the last run's
		// reason must not read as this one's. Nor is a failed run that is then
		// cancelled a failure any more.
		Set(`failure_detail = CASE WHEN ?0 IN (1, 2) OR ?1 = 4 THEN NULL ELSE failure_detail END`, status.State, status.StopReason).
		// Nor its outcome: the new run has not ended, and a cancelled one has
		// none.
		Set(`run_outcome = CASE WHEN ?0 IN (1, 2) OR ?1 = 4 THEN NULL ELSE run_outcome END`, status.State, status.StopReason)
}

// clearChildVerdict drops a child run's verdict (outcome) when its row is live
// again or cancelled: an agent that runs again and then ends normally declares
// none, so nothing else would clear it. A root run's stays until its next one.
func clearChildVerdict(q *bun.UpdateQuery, status core.WorkflowStatus) *bun.UpdateQuery {
	return q.Set(`outcome = CASE WHEN parent_id IS NOT NULL AND (?0 IN (1, 2) OR ?1 = 4) THEN NULL ELSE outcome END`, status.State, status.StopReason)
}

// UpdateWorkflowStatus moves a workflow to status. A missing workflow is
// svcerr.NotFound (and sql.ErrNoRows).
func UpdateWorkflowStatus(ctx context.Context, db orm.Context, id string, status core.WorkflowStatus) error {
	res, err := clearChildVerdict(setWorkflowStatus(db.Bun().NewUpdate().Model((*Workflow)(nil)), status), status).
		Where("id = ?", id).
		Exec(ctx)
	return requireOneRow(res, err, "workflow")
}

// CompareAndSwapWorkflowStatus moves a workflow to newStatus only while it is
// at expected, reporting whether it did. The comparison is over the PAIR: two
// rows that are each STOPPED for different reasons are different statuses,
// and a swap expecting one must not win against the other.
func CompareAndSwapWorkflowStatus(ctx context.Context, db orm.Context, id string, newStatus, expected core.WorkflowStatus) (bool, error) {
	res, err := clearChildVerdict(setWorkflowStatus(db.Bun().NewUpdate().Model((*Workflow)(nil)), newStatus), newStatus).
		Where("id = ?", id).
		Where("state = ?", expected.State).
		Where("stop_reason = ?", expected.StopReason).
		Exec(ctx)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// MarkWorkflowStartFailed stamps start_failed_at on a PENDING workflow whose
// start attempt failed, reporting whether it did. A workflow that already
// left PENDING (the run got there first) or already carries a stamp is left
// alone: the stamp is the time the start was first found failed.
func MarkWorkflowStartFailed(ctx context.Context, db orm.Context, id string) (bool, error) {
	res, err := db.Bun().NewUpdate().Model((*Workflow)(nil)).
		Set("start_failed_at = NOW()").
		Where("id = ?", id).
		Where("state = ?", core.WorkflowStatePending).
		Where("start_failed_at IS NULL").
		Exec(ctx)
	return rowsChanged(res, err)
}

// ClaimWorkflowStart clears a PENDING workflow's failed-start stamp before a
// retry of its start, reporting whether the workflow is still PENDING. False
// means the start is no longer this caller's to make: the run started, or a
// later trigger fire abandoned it (AbandonFailedWorkflowStart). One UPDATE,
// so it serializes with that abandon on the row lock: whichever commits
// first wins, and the other matches nothing.
//
// A root that holds a workflow-capacity slot is first stamped as a new start
// attempt, under its trigger event's row lock, BEFORE the root is claimed.
// That stamp is what keeps capacity recovery from releasing the slot while
// this start is in flight (ReleaseUnboundTriggerCapacity requires it to be
// older than core.StartAttemptBound). If recovery released the slot first,
// the start is no longer the caller's to make, and false is returned without
// claiming the root.
func ClaimWorkflowStart(ctx context.Context, db orm.Context, id string) (bool, error) {
	var released []bool
	if err := db.Bun().NewRaw(`UPDATE trigger_events SET capacity_start_attempt_at = clock_timestamp()
 WHERE capacity_workflow_id = ? AND outcome = 'launched' RETURNING capacity_released`, id).Scan(ctx, &released); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("stamp workflow capacity start attempt: %w", err)
	}
	for _, r := range released {
		if r {
			return false, nil
		}
	}
	res, err := db.Bun().NewUpdate().Model((*Workflow)(nil)).
		Set("start_failed_at = NULL").
		Where("id = ?", id).
		Where("state = ?", core.WorkflowStatePending).
		Exec(ctx)
	return rowsChanged(res, err)
}

// AbandonFailedWorkflowStart moves a PENDING workflow whose start failed to
// STOPPED/FAILED, reporting whether it did. False means it is not stranded:
// it left PENDING, or a retry of its start has claimed it (ClaimWorkflowStart
// cleared the stamp), so its run is starting.
func AbandonFailedWorkflowStart(ctx context.Context, db orm.Context, id string) (bool, error) {
	res, err := setWorkflowStatus(db.Bun().NewUpdate().Model((*Workflow)(nil)), core.Failed()).
		Where("id = ?", id).
		Where("state = ?", core.WorkflowStatePending).
		Where("start_failed_at IS NOT NULL").
		Exec(ctx)
	return rowsChanged(res, err)
}

// strandedStartsSQL is every PENDING root workflow whose launch committed (its
// chat has a launched trigger event) before cutoff and that no failed start
// has been recorded for. The launch time is the later of the root's creation
// and its event's: a branch's root is created when it is branched, long
// before its first send records the event and starts it.
var strandedStartsSQL = `
SELECT ` + columnsOf[Workflow]("w") + `
FROM workflows w
WHERE w.parent_id IS NULL
  AND w.state = ?0
  AND w.start_failed_at IS NULL
  AND w.created_at < ?1
  AND EXISTS (
      SELECT 1 FROM trigger_events e
      WHERE e.chat_id = w.chat_id
        AND e.outcome = ?2
        AND e.created_at < ?1
  )
ORDER BY w.created_at ASC
LIMIT ?3`

// ListStrandedWorkflowStarts is the PENDING roots whose launch committed
// before cutoff and whose start was never recorded as failed: either their
// start is still in flight (a slow one, or one the bound is shorter than) or
// whoever was starting them died between the commit and the Temporal start.
// The reconciler tells the two apart by asking Temporal.
func ListStrandedWorkflowStarts(ctx context.Context, db orm.Context, cutoff time.Time, limit int) ([]*core.Workflow, error) {
	var rows []*Workflow
	if err := db.Bun().NewRaw(strandedStartsSQL,
		core.WorkflowStatePending, cutoff, core.TriggerEventLaunched, limit,
	).Scan(ctx, &rows); err != nil {
		return nil, err
	}
	out := make([]*core.Workflow, len(rows))
	for i, row := range rows {
		out[i] = workflowToCore(row)
	}
	return out, nil
}

// rowsChanged reports whether an UPDATE matched a row.
func rowsChanged(res sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// SetWorkflowOutcome records the run's verdict, the Node.outcome of the
// terminal node it reached; "" clears it. Written once at completion and
// never reconciled from Temporal, unlike status: a graph that routes to its
// `failed` node is a COMPLETED Temporal execution, so the verdict has nowhere
// else to live. A missing workflow is svcerr.NotFound (and sql.ErrNoRows).
func SetWorkflowOutcome(ctx context.Context, db orm.Context, id, outcome string) error {
	var stored *string
	if outcome != "" {
		stored = &outcome
	}
	res, err := db.Bun().NewUpdate().Model((*Workflow)(nil)).
		Set("outcome = ?", stored).
		Where("id = ?", id).
		Exec(ctx)
	return requireOneRow(res, err, "workflow")
}

// SetWorkflowRunOutcome records how the run ended (core.Workflow.RunOutcome);
// "" clears it. Written in the transaction that writes the terminal status,
// so no reader sees a completed run without it. A missing workflow is
// svcerr.NotFound.
func SetWorkflowRunOutcome(ctx context.Context, db orm.Context, id, outcome string) error {
	var stored *string
	if outcome != "" {
		stored = &outcome
	}
	res, err := db.Bun().NewUpdate().Model((*Workflow)(nil)).
		Set("run_outcome = ?", stored).
		Where("id = ?", id).
		Exec(ctx)
	return requireOneRow(res, err, "workflow")
}

// SetWorkflowFailureDetail records why the run failed, on the run (see
// core.Workflow.FailureDetail). It is written in the transaction that writes
// the FAILED status; the next status that makes the row live again, or cancels
// it, clears it (setWorkflowStatus). A missing workflow is svcerr.NotFound.
func SetWorkflowFailureDetail(ctx context.Context, db orm.Context, id, detail string) error {
	var stored *string
	if detail != "" {
		stored = &detail
	}
	res, err := db.Bun().NewUpdate().Model((*Workflow)(nil)).
		Set("failure_detail = ?", stored).
		Where("id = ?", id).
		Exec(ctx)
	return requireOneRow(res, err, "workflow")
}

// RenamePendingWorkflow renames a workflow that has not started yet.
func RenamePendingWorkflow(ctx context.Context, db orm.Context, id, workflowName string) error {
	res, err := db.Bun().NewUpdate().Model((*Workflow)(nil)).
		Set("workflow_name = ?", workflowName).
		Where("id = ?", id).
		Where("state = ?", core.WorkflowStatePending).
		Exec(ctx)
	if err := requireOneRow(res, err, "workflow"); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return svcerr.FailedPrecondition("cannot update workflow name: workflow not found or status is not pending")
		}
		return err
	}
	return nil
}

// cascadeTerminalStatusSQL moves every LIVE descendant (active, or paused
// 3/3) of a workflow to STOPPED with the caller's stop reason. The reason is
// the caller's, not a constant: a descendant of a cancelled run was
// cancelled, and a fixed "completed" laundered every terminated subtree into
// a finished one. Recursive, because a spawn's own spawns must end too; a
// one-level cascade left grandchildren live forever, keeping the chat
// "active" in chats_with_activity.
//
// P5b L1b: the thread half of this cascade, CascadeTerminalStatusToThreadSubtree,
// is a threads query (queries/threads.sql) and ports with the threads lane.
const cascadeTerminalStatusSQL = `
WITH RECURSIVE descendants AS (
    SELECT c.id FROM workflows c WHERE c.parent_id = ?0
    UNION ALL
    SELECT g.id FROM workflows g
    JOIN descendants d ON g.parent_id = d.id
)
UPDATE workflows AS t
SET state = 3, stop_reason = ?1, completed_at = NOW()
FROM descendants
WHERE t.id = descendants.id
  AND (t.state = 2 OR (t.state = 3 AND t.stop_reason = 3))`

// CascadeTerminalStatusToDescendants drains a finished run's subtree. Only
// the stop reason is passed: every descendant it touches becomes STOPPED by
// definition, and the reason is the part that must not be laundered.
func CascadeTerminalStatusToDescendants(ctx context.Context, db orm.Context, parentID string, reason core.WorkflowStopReason) error {
	_, err := db.Bun().NewRaw(cascadeTerminalStatusSQL, parentID, reason).Exec(ctx)
	return err
}

// reapOrphanedDescendantsSQL enforces the invariant the cascade asserts from
// the other direction: a workflow whose parent is terminal is not running.
// The cascade only runs when the write path that ended the parent remembers
// to call it, and every TerminateWorkflow path skips it (a hard kill never
// runs the completion handler), stranding the subtree at running/paused:
// the reconciler skips workflows with a parent_id. Anchored on ANY terminal
// parent, so a terminal mid-tree spawn drains its own subtree, and each row
// inherits its terminal ANCESTOR's stop reason, as the direct cascade writes.
// A paused parent (3/3) has not ended, so its children are left alone.
const reapOrphanedDescendantsSQL = `
WITH RECURSIVE descendants AS (
    SELECT c.id, p.stop_reason AS terminal_reason FROM workflows c
    JOIN workflows p ON c.parent_id = p.id
    WHERE p.state = 3 AND p.stop_reason <> 3
    UNION ALL
    SELECT g.id, d.terminal_reason FROM workflows g
    JOIN descendants d ON g.parent_id = d.id
)
UPDATE workflows AS t
SET state = 3, stop_reason = descendants.terminal_reason, completed_at = NOW()
FROM descendants
WHERE t.id = descendants.id
  AND (t.state = 2 OR (t.state = 3 AND t.stop_reason = 3))
RETURNING t.id AS workflow_id, t.chat_id, t.stop_reason`

// ReapOrphanedWorkflowDescendants ends every live workflow under a terminal
// ancestor and returns the rows it moved: whether a reap is a bug depends on
// how the run ended, so the reconciler needs the ids to ask Temporal.
func ReapOrphanedWorkflowDescendants(ctx context.Context, db orm.Context) ([]core.ReapedWorkflow, error) {
	var rows []struct {
		WorkflowID string                  `bun:"workflow_id"`
		ChatID     string                  `bun:"chat_id"`
		StopReason core.WorkflowStopReason `bun:"stop_reason"`
	}
	if err := db.Bun().NewRaw(reapOrphanedDescendantsSQL).Scan(ctx, &rows); err != nil {
		return nil, err
	}
	reaped := make([]core.ReapedWorkflow, len(rows))
	for i, row := range rows {
		reaped[i] = core.ReapedWorkflow{WorkflowID: row.WorkflowID, ChatID: row.ChatID, StopReason: row.StopReason}
	}
	return reaped, nil
}

// reviveSubtreeLiveAtSQL moves every DESCENDANT workflow that was live at a
// reset point back to active, AND the threads those rows own, AND the root's
// own thread, in one statement, counting each. The inverse of the two
// terminal cascades for a subtree a reset-and-replay is bringing back.
//
// Every sub-agent runs INLINE in the root's Temporal execution but owns its
// own workflows and threads rows, so killing the root stamped them failed,
// and replay rebuilds them without re-running the "started" activity (it is
// in the replayed history). Measured: six live agents shown failed, chat
// abe58f03, dev-docs/incidents/2026-09-29-reconciler-false-wedge.md.
//
// The predicate is a time window, the only thing that separates work the new
// run will redo from work it will merely replay: the row existed at the reset
// point (created_at <= T), and had not finished by it (completed_at NULL or
// > T). Only rows STOPPED for a reason other than paused move: paused rows
// are ResumeWorkflowsByChat's, and active/pending rows are already right.
// Recursive over parent_id, like the cascade.
//
// The thread half is a data-modifying CTE over the workflow half's RETURNING:
// it cannot re-derive the set afterwards (revived rows no longer match the
// terminal predicate), and one statement is one atomic write, so no
// reconciler pass sees revived workflows with failed threads. How the replaced
// run ended (outcome, run_outcome) goes with it. It is guarded
// to terminal thread statuses (3,4,5), as ReviveThread is.
//
// P5b L1b: this one statement writes threads too. It is ported here whole
// rather than split across lanes, because splitting it would break the
// atomicity above.
const reviveSubtreeLiveAtSQL = `
WITH RECURSIVE descendants AS (
    SELECT c.id FROM workflows c WHERE c.parent_id = ?0::text
    UNION ALL
    SELECT g.id FROM workflows g
    JOIN descendants d ON g.parent_id = d.id
),
revived_workflows AS (
    UPDATE workflows AS t
    SET state = 2, stop_reason = 0, completed_at = NULL, outcome = NULL, run_outcome = NULL
    FROM descendants
    WHERE t.id = descendants.id
      AND t.state = 3 AND t.stop_reason <> 3
      AND t.created_at <= ?1::timestamptz
      AND (t.completed_at IS NULL OR t.completed_at > ?1::timestamptz)
    RETURNING t.id
),
revived_threads AS (
    UPDATE threads AS th
    SET status = 2, completed_at = NULL
    WHERE th.status IN (3, 4, 5)
      AND (th.workflow_id IN (SELECT id FROM revived_workflows)
           OR th.id = ?0::text)
    RETURNING th.id
)
SELECT
    (SELECT count(*) FROM revived_workflows) AS workflows_revived,
    (SELECT count(*) FROM revived_threads) AS threads_revived`

// ReviveSubtreeLiveAt brings back the descendants a reset-and-replay is about
// to re-execute, and their threads, reporting how many of each it moved.
func ReviveSubtreeLiveAt(ctx context.Context, db orm.Context, rootWorkflowID string, at time.Time) (workflowsRevived, threadsRevived int64, err error) {
	var row struct {
		WorkflowsRevived int64 `bun:"workflows_revived"`
		ThreadsRevived   int64 `bun:"threads_revived"`
	}
	if err := db.Bun().NewRaw(reviveSubtreeLiveAtSQL, rootWorkflowID, at).Scan(ctx, &row); err != nil {
		return 0, 0, err
	}
	return row.WorkflowsRevived, row.ThreadsRevived, nil
}

// PauseRunningWorkflowsByChat pauses every active workflow of a chat, child
// workflows (agent threads) included, so chats_with_activity reports the
// chat as paused. A compaction is not among them: it never pauses, and pausing
// the chat cancels it, so its row stays active until it has ended.
func PauseRunningWorkflowsByChat(ctx context.Context, db orm.Context, chatID string) error {
	_, err := db.Bun().NewUpdate().Model((*Workflow)(nil)).
		Set("state = ?", core.WorkflowStateStopped).
		Set("stop_reason = ?", core.StopReasonPaused).
		Where("chat_id = ?", chatID).
		Where("state = ?", core.WorkflowStateActive).
		Where("workflow_name <> ?", core.CompactWorkflowName).
		Exec(ctx)
	return err
}

// ResumeWorkflowsByChat resumes every paused workflow of a chat.
func ResumeWorkflowsByChat(ctx context.Context, db orm.Context, chatID string) error {
	_, err := db.Bun().NewUpdate().Model((*Workflow)(nil)).
		Set("state = ?", core.WorkflowStateActive).
		Set("stop_reason = ?", core.StopReasonUnspecified).
		Where("chat_id = ?", chatID).
		Where("state = ?", core.WorkflowStateStopped).
		Where("stop_reason = ?", core.StopReasonPaused).
		Exec(ctx)
	return err
}

// RecordWorkflowSource stores where a run's definitions come from (the
// db.RunWorkflowSource JSON). changed is false when the run already recorded
// exactly this, or has no row.
//
// shadowed_children, once set (MarkWorkflowShadowedChildren), survives a
// re-record: a continue-as-new successor records its root again, and that
// must not clear what an earlier load of the run found.
func RecordWorkflowSource(ctx context.Context, db orm.Context, id, sourceJSON string) (changed bool, err error) {
	const merged = `(?::jsonb || CASE WHEN COALESCE(NULLIF(workflow_source_json, '')::jsonb, '{}'::jsonb) ->> 'shadowed_children' = 'true'
		THEN '{"shadowed_children":true}'::jsonb ELSE '{}'::jsonb END)`
	res, err := db.Bun().NewUpdate().Model((*Workflow)(nil)).
		Set("workflow_source_json = "+merged+"::text", sourceJSON).
		Where("id = ?", id).
		Where("NULLIF(workflow_source_json, '')::jsonb IS DISTINCT FROM "+merged, sourceJSON).
		Exec(ctx)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// MarkWorkflowShadowedChildren sets shadowed_children on the run's workflow
// source (db.RunWorkflowSource.ShadowedChildren), creating the record when the
// run has none yet. It only ever sets it, and fails when the run has no row.
func MarkWorkflowShadowedChildren(ctx context.Context, db orm.Context, id string) error {
	res, err := db.Bun().NewRaw(`UPDATE workflows
SET workflow_source_json = (COALESCE(NULLIF(workflow_source_json, '')::jsonb, '{}'::jsonb) || '{"shadowed_children":true}'::jsonb)::text
WHERE id = ?`, id).Exec(ctx)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return fmt.Errorf("%w: %s", svcerr.NotFound("workflow"), id)
	}
	return nil
}

// GetWorkflowSourceJSON is the workflow source a run recorded, nil when it
// recorded none; a run that does not exist is a not-found error.
func GetWorkflowSourceJSON(ctx context.Context, db orm.Context, id string) (*string, error) {
	row := new(Workflow)
	err := db.Bun().NewSelect().Model(row).Column(WorkflowFieldWorkflowSourceJSON).Where("id = ?", id).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", svcerr.NotFound("workflow"), id)
	}
	if err != nil {
		return nil, err
	}
	return row.WorkflowSourceJSON, nil
}

// RunApprovalDeciders is, for each run the workflows ids belong to (a run's
// root, or a workflow it started, at any depth), the `approval.decider` its
// root recorded with its workflow source (db.RunWorkflowSource): "" where
// the root declared none. When none of ids is a workflow, it is every root
// run of chatID instead ("" names no chat). unknown counts the roots that
// recorded no source at all (a run that started before sources were
// recorded, or whose source could not be described), whose decider cannot
// be read. A root is counted once however many ids reach it.
func RunApprovalDeciders(ctx context.Context, db orm.Context, ids []string, chatID string) (deciders []string, unknown int, err error) {
	if len(ids) > 0 {
		deciders, unknown, err = runApprovalDeciders(ctx, db, `SELECT id, parent_id, workflow_source_json, 0 FROM workflows WHERE id = ANY($1::text[])`, ids)
		if err != nil || len(deciders)+unknown > 0 {
			return deciders, unknown, err
		}
	}
	if chatID == "" {
		return nil, 0, nil
	}
	return runApprovalDeciders(ctx, db, `SELECT id, parent_id, workflow_source_json, 0 FROM workflows
    WHERE chat_id = $1 AND (parent_id IS NULL OR parent_id = '')`, chatID)
}

// runApprovalDeciders walks seed (a SELECT of id, parent_id,
// workflow_source_json, 0 over workflows, with one parameter) up to its
// roots and reads each root's recorded approval decider.
func runApprovalDeciders(ctx context.Context, db orm.Context, seed string, arg any) (deciders []string, unknown int, err error) {
	rows, err := db.Query(ctx, `WITH RECURSIVE up (id, parent_id, workflow_source_json, depth) AS (
    `+seed+`
    UNION
    SELECT w.id, w.parent_id, w.workflow_source_json, up.depth + 1
    FROM workflows w JOIN up ON w.id = up.parent_id
    WHERE up.depth < 64
)
SELECT DISTINCT id, workflow_source_json IS NULL, COALESCE(workflow_source_json::jsonb ->> 'approval_decider', '')
FROM up WHERE parent_id IS NULL OR parent_id = ''`, arg)
	if err != nil {
		return nil, 0, fmt.Errorf("read the approval decider of runs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id      string
			missing bool
			decider string
		)
		if err := rows.Scan(&id, &missing, &decider); err != nil {
			return nil, 0, fmt.Errorf("read the approval decider of runs: %w", err)
		}
		if missing {
			unknown++
			continue
		}
		deciders = append(deciders, decider)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("read the approval decider of runs: %w", err)
	}
	return deciders, unknown, nil
}

func workflowToCore(row *Workflow) *core.Workflow {
	w := &core.Workflow{
		ID:              row.ID,
		ParentID:        row.ParentID,
		ChatID:          row.ChatID,
		WorkflowName:    row.WorkflowName,
		Thread:          row.Thread,
		Status:          core.WorkflowStatus{StopReason: row.StopReason},
		SpawnedByNodeID: row.SpawnedByNodeID,
		LoopIteration:   row.LoopIteration,
		CreatedAt:       row.CreatedAt,
		CompletedAt:     row.CompletedAt,
		WorkerStartedAt: row.WorkerStartedAt,
		WorkerStoppedAt: row.WorkerStoppedAt,
		StartFailedAt:   row.StartFailedAt,
		Outcome:         row.Outcome,
		FailureDetail:   row.FailureDetail,
		RunOutcome:      row.RunOutcome,
		OwnerUserID:     row.OwnerUserID,
		OrgID:           row.OrgID,
		EndUserID:       row.EndUserID,
	}
	if row.State != nil {
		w.Status.State = *row.State
	}
	return w
}

// requireOneRow turns an UPDATE that matched no row into missing(entity):
// svcerr.NotFound, and errors.Is(err, sql.ErrNoRows), the answer the :one
// queries these replace gave.
func requireOneRow(res sql.Result, err error, entity string) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return missing(entity)
	}
	return nil
}

// ignoreNotFound keeps a by-key write of a missing row the no-op its :exec
// predecessor was. Every generated miss is errors.Is(sql.ErrNoRows).
func ignoreNotFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

// WorkflowExtra carries fields on Workflow that are NOT columns — computed
// values, transient state, anything derived rather than stored. Workflow is
// embedded on WorkflowExtra (see workflow_orm.go), so a field added here is a field on
// every Workflow value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type WorkflowExtra struct {
}
