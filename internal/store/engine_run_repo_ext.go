package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
)

// The engine_runs table: Reliant Engine's record of a run it started
// (reliant.engine.v1 EngineRunService), beside the run itself (the workflows
// row): the app that started it, its org, the end user it was for and the
// app's metadata tags. These are its statements; internal/handlers/engine_run
// owns the rules.

// EngineRun is one engine_runs row.
type EngineRun struct {
	RunID string
	// UserID is the app (an org's service account) that started the run.
	UserID string
	OrgID  string
	// Workflow is the workflow as StartRun named it.
	Workflow string
	// EndUser is the app's opaque id for the end user; "" for none.
	EndUser string
	// Metadata is the app's tags; never nil once read.
	Metadata  map[string]string
	CreatedAt time.Time
}

// EngineRunStatus is a run's lifecycle status as Engine reports it, derived
// from the workflows row's state and stop reason (EngineRunStatusOf).
type EngineRunStatus string

const (
	EngineRunPending   EngineRunStatus = "pending"
	EngineRunRunning   EngineRunStatus = "running"
	EngineRunPaused    EngineRunStatus = "paused"
	EngineRunCompleted EngineRunStatus = "completed"
	EngineRunFailed    EngineRunStatus = "failed"
	EngineRunCanceled  EngineRunStatus = "canceled"
)

// The workflows.state and workflows.stop_reason values (core.WorkflowState,
// core.WorkflowStopReason, which are reliant.v1's wire numbers).
const (
	wfStatePending    = 1
	wfStateActive     = 2
	wfStateStopped    = 3
	wfStopUnspecified = 0
	wfStopCompleted   = 1
	wfStopFailed      = 2
	wfStopPaused      = 3
	wfStopCancelled   = 4
)

// EngineRunStatusOf is the status of a run in state with stopReason. A
// stopped run with no recorded reason (rows from before reasons) completed.
func EngineRunStatusOf(state, stopReason int) EngineRunStatus {
	switch state {
	case wfStatePending:
		return EngineRunPending
	case wfStateActive:
		return EngineRunRunning
	}
	switch stopReason {
	case wfStopPaused:
		return EngineRunPaused
	case wfStopFailed:
		return EngineRunFailed
	case wfStopCancelled:
		return EngineRunCanceled
	}
	return EngineRunCompleted
}

// engineRunStatusSQL is the predicate over w (workflows) of each status;
// EngineRunStatusOf is its inverse, and TestEngineRunStatusSQLMatches pins
// the two.
var engineRunStatusSQL = map[EngineRunStatus]string{
	EngineRunPending:   fmt.Sprintf("w.state = %d", wfStatePending),
	EngineRunRunning:   fmt.Sprintf("w.state = %d", wfStateActive),
	EngineRunPaused:    fmt.Sprintf("(w.state = %d AND w.stop_reason = %d)", wfStateStopped, wfStopPaused),
	EngineRunCompleted: fmt.Sprintf("(w.state = %d AND w.stop_reason IN (%d, %d))", wfStateStopped, wfStopUnspecified, wfStopCompleted),
	EngineRunFailed:    fmt.Sprintf("(w.state = %d AND w.stop_reason = %d)", wfStateStopped, wfStopFailed),
	EngineRunCanceled:  fmt.Sprintf("(w.state = %d AND w.stop_reason = %d)", wfStateStopped, wfStopCancelled),
}

// EngineRunView is an engine_runs row with its run's lifecycle, as ListRuns
// and GetRun answer it.
type EngineRunView struct {
	EngineRun
	// EndUserID is the end-user principal the run is attributed to
	// (workflows.end_user_id, engine_end_users.id); "" for none.
	EndUserID   string
	Status      EngineRunStatus
	Outcome     string
	CompletedAt *time.Time
}

// EngineRunCursor is the keyset position after the last run of a page.
type EngineRunCursor struct {
	CreatedAt time.Time
	RunID     string
}

// EngineRunFilters narrow ListEngineRuns. UserID and OrgID are required: a
// list is always one app's runs in one org.
type EngineRunFilters struct {
	UserID string
	OrgID  string
	// EndUser, when set, keeps only that end user's runs (the app's own id
	// for them, engine_runs.end_user).
	EndUser *string
	// EndUserID, when set, keeps only the runs attributed to that end-user
	// principal (workflows.end_user_id): what an end-user session token's
	// list is pinned to.
	EndUserID *string
	// Workflows, when any, keeps only runs of one of them.
	Workflows []string
	// Statuses, when any, keeps only runs in one of them.
	Statuses []EngineRunStatus
	// Metadata, when any, keeps only runs tagged with every pair.
	Metadata map[string]string
	// After resumes below this position (newest first).
	After *EngineRunCursor
	// Limit is the page size; at least 1.
	Limit int
}

// RecordEngineRun inserts r, or leaves the row a previous record of the same
// run wrote (a replayed start records again): the first record wins.
func RecordEngineRun(ctx context.Context, db orm.Context, r EngineRun) error {
	if r.RunID == "" || r.UserID == "" || r.OrgID == "" || r.Workflow == "" {
		return errors.New("record engine run: run, user, org and workflow are required")
	}
	meta, err := json.Marshal(nonNilMetadata(r.Metadata))
	if err != nil {
		return fmt.Errorf("record engine run: encode metadata: %w", err)
	}
	var endUser any
	if r.EndUser != "" {
		endUser = r.EndUser
	}
	created := r.CreatedAt
	if created.IsZero() {
		created = time.Now()
	}
	if _, err := db.Exec(ctx, `INSERT INTO engine_runs (run_id, user_id, org_id, workflow, end_user, metadata, created_at)
VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7)
ON CONFLICT (run_id) DO NOTHING`, r.RunID, r.UserID, r.OrgID, r.Workflow, endUser, string(meta), created.UTC()); err != nil {
		return fmt.Errorf("record engine run: %w", err)
	}
	return nil
}

// ChatRunNamesEndUser reports whether a run in chatID was started through
// Engine for an end user (engine_runs.end_user). It reads the chat's runs
// (idx_workflows_chat_state) and each one's record (engine_runs_pkey).
func ChatRunNamesEndUser(ctx context.Context, db orm.Context, chatID string) (bool, error) {
	var named bool
	if err := db.QueryRow(ctx, chatRunNamesEndUserSQL, chatID).Scan(&named); err != nil {
		return false, fmt.Errorf("read the end user of chat %s's runs: %w", chatID, err)
	}
	return named, nil
}

// Each OFFSET 0 holds the order, chat first: left to itself the planner may
// read every chat's runs, or every record naming an end user.
const chatRunNamesEndUserSQL = `SELECT EXISTS (
    SELECT 1 FROM (SELECT id FROM workflows WHERE chat_id = $1 OFFSET 0) w
    CROSS JOIN LATERAL (
        SELECT 1 FROM engine_runs er WHERE er.run_id = w.id AND er.end_user IS NOT NULL OFFSET 0) r)`

const engineRunViewColumns = `er.run_id, er.user_id, er.org_id, er.workflow, er.end_user, er.metadata, er.created_at,
    w.state, w.stop_reason, w.outcome, w.completed_at, w.end_user_id`

// GetEngineRun reads runID's record and lifecycle. found is false when the
// run has none (it was not started through Engine, or does not exist).
func GetEngineRun(ctx context.Context, db orm.Context, runID string) (view EngineRunView, found bool, err error) {
	row := db.QueryRow(ctx, `SELECT `+engineRunViewColumns+`
FROM engine_runs er JOIN workflows w ON w.id = er.run_id
WHERE er.run_id = $1`, runID)
	view, err = scanEngineRunView(row)
	if isNoRows(err) {
		return EngineRunView{}, false, nil
	}
	if err != nil {
		return EngineRunView{}, false, fmt.Errorf("get engine run: %w", err)
	}
	return view, true, nil
}

// ListEngineRuns lists f.UserID's runs in f.OrgID, newest first, narrowed by
// f; more reports whether another page follows.
func ListEngineRuns(ctx context.Context, db orm.Context, f EngineRunFilters) (runs []EngineRunView, more bool, err error) {
	if f.UserID == "" || f.OrgID == "" {
		return nil, false, errors.New("list engine runs: user and org are required")
	}
	if f.Limit <= 0 {
		return nil, false, errors.New("list engine runs: limit must be positive")
	}
	where := []string{"er.user_id = $1", "er.org_id = $2"}
	args := []any{f.UserID, f.OrgID}
	arg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	if f.EndUser != nil {
		where = append(where, "er.end_user = "+arg(*f.EndUser))
	}
	if f.EndUserID != nil {
		where = append(where, "w.end_user_id = "+arg(*f.EndUserID))
	}
	if len(f.Workflows) > 0 {
		where = append(where, "er.workflow = ANY("+arg(f.Workflows)+"::text[])")
	}
	if len(f.Statuses) > 0 {
		var ors []string
		for _, s := range f.Statuses {
			p, ok := engineRunStatusSQL[s]
			if !ok {
				return nil, false, fmt.Errorf("list engine runs: unknown status %q", s)
			}
			ors = append(ors, p)
		}
		where = append(where, "("+strings.Join(ors, " OR ")+")")
	}
	if len(f.Metadata) > 0 {
		meta, err := json.Marshal(f.Metadata)
		if err != nil {
			return nil, false, fmt.Errorf("list engine runs: encode metadata: %w", err)
		}
		where = append(where, "er.metadata @> "+arg(string(meta))+"::jsonb")
	}
	if f.After != nil {
		where = append(where, "(er.created_at, er.run_id) < ("+arg(f.After.CreatedAt.UTC())+", "+arg(f.After.RunID)+")")
	}
	limit := arg(f.Limit + 1)
	rows, err := db.Query(ctx, `SELECT `+engineRunViewColumns+`
FROM engine_runs er JOIN workflows w ON w.id = er.run_id
WHERE `+strings.Join(where, " AND ")+`
ORDER BY er.created_at DESC, er.run_id DESC
LIMIT `+limit, args...)
	if err != nil {
		return nil, false, fmt.Errorf("list engine runs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		v, err := scanEngineRunView(rows)
		if err != nil {
			return nil, false, fmt.Errorf("list engine runs: %w", err)
		}
		runs = append(runs, v)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("list engine runs: %w", err)
	}
	if len(runs) > f.Limit {
		return runs[:f.Limit], true, nil
	}
	return runs, false, nil
}

type rowScanner interface{ Scan(dest ...any) error }

func scanEngineRunView(row rowScanner) (EngineRunView, error) {
	var (
		v           EngineRunView
		endUser     sql.NullString
		meta        []byte
		state, stop int
		outcome     sql.NullString
		completedAt sql.NullTime
		endUserID   sql.NullString
	)
	if err := row.Scan(&v.RunID, &v.UserID, &v.OrgID, &v.Workflow, &endUser, &meta, &v.CreatedAt,
		&state, &stop, &outcome, &completedAt, &endUserID); err != nil {
		return EngineRunView{}, err
	}
	v.EndUser = endUser.String
	v.EndUserID = endUserID.String
	v.Metadata = map[string]string{}
	if len(meta) > 0 {
		if err := json.Unmarshal(meta, &v.Metadata); err != nil {
			return EngineRunView{}, fmt.Errorf("decode metadata of run %s: %w", v.RunID, err)
		}
	}
	v.Status = EngineRunStatusOf(state, stop)
	v.Outcome = outcome.String
	if completedAt.Valid {
		t := completedAt.Time
		v.CompletedAt = &t
	}
	return v, nil
}

func nonNilMetadata(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

// EnginePendingKind is what an EnginePendingItem is.
type EnginePendingKind string

const (
	EnginePendingApproval EnginePendingKind = "approval"
	EnginePendingQuestion EnginePendingKind = "question"
)

// EnginePendingItem is one approval or question an Engine run is waiting
// on, as EngineApprovalService.ListPending answers it.
type EnginePendingItem struct {
	Kind EnginePendingKind
	// ID is the approval's or the question's.
	ID        string
	CreatedAt time.Time
	// RunID is the Engine run (engine_runs) the item's chat belongs to;
	// EndUser the app's own id for its end user ("" for none).
	RunID   string
	EndUser string
	// ApprovalDecider is the run's root `approval.decider` ("" for the
	// default).
	ApprovalDecider string
	// Approvals only.
	Title        string
	ApprovalType int32
	BatchID      string
	// Questions only.
	QuestionMetadata *string
	StepID           string
	Async            bool
}

// EnginePendingCursor is the keyset position after the last item of a page
// (oldest first).
type EnginePendingCursor struct {
	CreatedAt time.Time
	ID        string
}

// EnginePendingFilters narrow ListEnginePending. UserID and OrgID are
// required: a list is always one app's items in one org.
type EnginePendingFilters struct {
	UserID string
	OrgID  string
	// EndUser keeps the runs of the end user the app names so
	// (engine_runs.end_user).
	EndUser *string
	// EndUserID keeps the chats attributed to that end-user principal
	// (chats.end_user_id): what an end-user session token is pinned to.
	EndUserID *string
	// RunID keeps one run's items.
	RunID *string
	After *EnginePendingCursor
	Limit int
}

// enginePendingRun is the Engine run of chat c (the first Engine started in
// it, which is the only one: every StartRun creates its own chat), with its
// end user and its root's recorded approval decider.
const enginePendingRun = `JOIN LATERAL (
    SELECT er.run_id, COALESCE(er.end_user, '') AS end_user,
        COALESCE(rw.workflow_source_json::jsonb ->> 'approval_decider', '') AS decider
    FROM engine_runs er JOIN workflows rw ON rw.id = er.run_id
    WHERE rw.chat_id = c.id AND er.org_id = c.org_id
    ORDER BY er.created_at, er.run_id
    LIMIT 1
) r ON true`

// ListEnginePending lists the pending approvals and questions of f.UserID's
// Engine runs in f.OrgID, oldest first, narrowed by f; more reports whether
// another page follows.
func ListEnginePending(ctx context.Context, db orm.Context, f EnginePendingFilters) (items []EnginePendingItem, more bool, err error) {
	if f.UserID == "" || f.OrgID == "" {
		return nil, false, errors.New("list engine pending: user and org are required")
	}
	if f.Limit <= 0 {
		return nil, false, errors.New("list engine pending: limit must be positive")
	}
	where := []string{"c.user_id = $1", "c.org_id = $2"}
	args := []any{f.UserID, f.OrgID}
	arg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	if f.EndUser != nil {
		where = append(where, "r.end_user = "+arg(*f.EndUser))
	}
	if f.EndUserID != nil {
		where = append(where, "c.end_user_id = "+arg(*f.EndUserID))
	}
	if f.RunID != nil {
		where = append(where, "r.run_id = "+arg(*f.RunID))
	}
	common := strings.Join(where, " AND ")
	outer := "true"
	if f.After != nil {
		outer = "(p.created_at, p.id) > (" + arg(f.After.CreatedAt.UTC()) + ", " + arg(f.After.ID) + ")"
	}
	limit := arg(f.Limit + 1)
	rows, err := db.Query(ctx, `SELECT p.kind, p.id, p.created_at, p.run_id, p.end_user, p.decider,
    p.title, p.approval_type, p.batch_id, p.metadata, p.step_id, p.async
FROM (
    SELECT 'approval' AS kind, a.id, a.created_at, r.run_id, r.end_user, r.decider,
        a.title, a.approval_type, COALESCE(a.batch_id, '') AS batch_id, NULL::text AS metadata, '' AS step_id, false AS async
    FROM approvals a JOIN chats c ON c.id = a.chat_id `+enginePendingRun+`
    WHERE a.status = 1 AND NOT `+InformationalApprovalSQL+` AND `+common+`
    UNION ALL
    SELECT 'question', q.id, q.created_at, r.run_id, r.end_user, r.decider,
        '', 0, '', q.metadata, q.step_id, q.async
    FROM questions q JOIN chats c ON c.id = q.chat_id `+enginePendingRun+`
    WHERE q.status = 1 AND `+common+`
) p
WHERE `+outer+`
ORDER BY p.created_at, p.id
LIMIT `+limit, args...)
	if err != nil {
		return nil, false, fmt.Errorf("list engine pending: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			it   EnginePendingItem
			kind string
			meta sql.NullString
		)
		if err := rows.Scan(&kind, &it.ID, &it.CreatedAt, &it.RunID, &it.EndUser, &it.ApprovalDecider,
			&it.Title, &it.ApprovalType, &it.BatchID, &meta, &it.StepID, &it.Async); err != nil {
			return nil, false, fmt.Errorf("list engine pending: %w", err)
		}
		it.Kind = EnginePendingKind(kind)
		if meta.Valid {
			m := meta.String
			it.QuestionMetadata = &m
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("list engine pending: %w", err)
	}
	if len(items) > f.Limit {
		return items[:f.Limit], true, nil
	}
	return items, false, nil
}
