// Copyright (c) 2025 Reliant Labs
package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// The cross-cutting run list (RunService.ListRuns, the list_runs tool), the
// forge-ORM port of queries/runs.sql (P5b lane L2). A run has no table of its
// own: it is a chat row (chat id == root workflow id), so the list is
// chats_with_activity joined to its root workflow and, for automation-fired
// runs, to the trigger. display_state is the one status vocabulary the UI
// shows, derived once in chats_with_activity.display_state so a filter on it
// and the label a row carries cannot disagree:
//
//	1 queued       no root workflow row yet, or PENDING
//	2 running      ACTIVE
//	3 needs-input  ACTIVE and activity = awaiting input (2)
//	8 waiting-for-machine  ACTIVE and activity = waiting for daemon (5)
//	4 paused       STOPPED, stop_reason PAUSED (3)
//	5 completed    STOPPED, stop_reason COMPLETED (1)
//	6 failed       STOPPED, stop_reason FAILED (2)
//	7 cancelled    STOPPED, stop_reason CANCELLED (4)
//
// The row set is one hand-written select (runRowsSQL); the filters a caller
// sets are composed onto it with the bun builder, so an unset filter adds no
// predicate at all.

// runRowsSQL is one row per run of user ?0, as the r of the list queries.
// The parent chat of an agent-started run lives only in its launch event's
// payload, looked up for agent.start_run chats alone, by chat id
// (idx_trigger_events_chat), so every other row pays nothing. The parent's
// title is owner-scoped: a parent that is not the caller's contributes none.
//
// activity_at is the last activity the run's own row and its root workflow's
// row record, so ordering by it costs no read past them. chats.last_active
// alone is not activity: only a rename or a state change (archive, restore)
// writes it, so a chat in use for weeks keeps the last_active it was created
// with. The root workflow's row moves with every turn: a turn starts its
// worker and, ending, stamps completed_at (a later turn revives it). What
// neither row records is a message in a run still going; ListRuns adds the
// newest message for the rows of the page alone (runPageSQL).
// chats.updated_at is left out on purpose: marking a chat read and pinning
// its machine move it, and neither is activity in the run.
const runRowsSQL = `
    SELECT
        c.id AS chat_id,
        COALESCE(c.workflow_id, c.id)::text AS run_id,
        c.title,
        c.project_id,
        c.created_at,
        c.last_active,
        GREATEST(c.last_active, rw.completed_at, rw.worker_started_at, rw.worker_stopped_at) AS activity_at,
        rw.completed_at AS completed_at,
        rw.failure_detail AS failure_detail,
        COALESCE(rw.workflow_name, c.workflow_name, '')::text AS workflow_name,
        rw.outcome AS outcome,
        rw.run_outcome AS run_outcome,
        rw.state AS root_state,
        rw.stop_reason AS root_stop_reason,
        c.activity,
        c.launch_kind,
        c.trigger_id,
        t.name AS trigger_name,
        c.active_daemon_id,
        COALESCE(c.display_state, 1)::integer AS display_state,
        c.state AS chat_state,
        COALESCE(pe.parent_chat_id, '')::text AS parent_chat_id,
        pc.title AS parent_chat_title,
        c.org_id
    FROM chats_with_activity c
    LEFT JOIN workflows rw ON rw.id = c.workflow_id
    LEFT JOIN triggers t ON t.id = c.trigger_id AND t.user_id = c.user_id
    LEFT JOIN LATERAL (
        SELECT te.payload->>'parent_chat_id' AS parent_chat_id
        FROM trigger_events te
        WHERE te.chat_id = c.id AND c.launch_kind = 'agent.start_run'
        ORDER BY te.created_at ASC, te.id ASC
        LIMIT 1
    ) pe ON true
    LEFT JOIN chats pc ON pc.id = pe.parent_chat_id AND pc.user_id = c.user_id
    WHERE c.user_id = ?0`

// runEndUserChatsSQL narrows the list to one end user's chats, from the
// chats' own rows (idx_chats_end_user).
const runEndUserChatsSQL = `r.chat_id IN (SELECT ec.id FROM chats ec WHERE ec.end_user_id = ?)`

// runChildOfSQL narrows runRowsSQL to the runs an agent started from chat
// ?1: the reverse direction of the parent lookup, driven from
// idx_trigger_events_parent_chat.
const runChildOfSQL = `
      AND c.id IN (
            SELECT te.chat_id FROM trigger_events te
            WHERE te.kind = 'agent.start_run'
              AND te.payload->>'parent_chat_id' = ?1::text
              AND te.chat_id IS NOT NULL)`

// runStateChatsSQL narrows the runs to the chats that can be in one of states:
// those with a workflow in the lifecycle those states derive from. It is ""
// when it would not narrow (COMPLETED is asked for).
//
// It changes no result: display_state stays the filter, and a run's root
// workflow is a workflow of its own chat, so every run the filter keeps is in
// this set. What it changes is the plan. display_state is computed per row, so
// a filter on it alone makes Postgres walk every chat the user owns, newest
// first, until the page is full. States few runs are in never fill it: on the
// heaviest prod account (183,744 chats on 2026-12-23) the Runs page's Live
// filter matched about 45 and ran past the web client's 10s budget (obs
// f0bf5f96). With this the plan starts from idx_workflows_state and probes
// chats by key.
//
// Almost every run ends COMPLETED, so a page of those fills at once from the
// newest chats, and starting from the workflows would read nearly all of them.
//
// A queued run may have no root workflow row, so no workflow finds it: those
// chats come from idx_chats_no_root_workflow. A chat naming a root that does
// not exist does not arise: every chat is created with its root workflow in one
// transaction, and they are deleted in one.
//
// The states are literals, not parameters, so even a generic plan estimates
// them from the columns' statistics as the view's own probes are.
func runStateChatsSQL(userID string, states []core.RunDisplayState) (string, []any) {
	var pending, active bool
	var stopReasons []core.WorkflowStopReason
	for _, st := range states {
		switch st {
		case core.RunDisplayQueued:
			pending = true
		case core.RunDisplayRunning, core.RunDisplayNeedsInput, core.RunDisplayWaitingForMachine:
			active = true
		case core.RunDisplayPaused:
			stopReasons = append(stopReasons, core.StopReasonPaused)
		case core.RunDisplayFailed:
			stopReasons = append(stopReasons, core.StopReasonFailed)
		case core.RunDisplayCancelled:
			stopReasons = append(stopReasons, core.StopReasonCancelled)
		default:
			return "", nil
		}
	}
	var lifecycles []string
	if pending {
		lifecycles = append(lifecycles, fmt.Sprintf("w.state = %d", int32(core.WorkflowStatePending)))
	}
	if active {
		lifecycles = append(lifecycles, fmt.Sprintf("w.state = %d", int32(core.WorkflowStateActive)))
	}
	for _, reason := range stopReasons {
		lifecycles = append(lifecycles, fmt.Sprintf("(w.state = %d AND w.stop_reason = %d)", int32(core.WorkflowStateStopped), int32(reason)))
	}
	if len(lifecycles) == 0 {
		return "", nil
	}
	var args []any
	chats := "SELECT w.chat_id FROM workflows w WHERE " + strings.Join(lifecycles, " OR ")
	if pending {
		chats += " UNION ALL SELECT nr.id FROM chats nr WHERE nr.user_id = ? AND nr.workflow_id IS NULL"
		args = append(args, userID)
	}
	return "r.chat_id IN (" + chats + ")", args
}

// runTriggerChatsSQL narrows the runs to the chats one of the trigger's events
// started. Like runStateChatsSQL it changes no result, only the plan: r.trigger_id
// is read from the chat's own events, so every run that filter keeps is in this
// set, while the filter alone reads the events of every chat the user owns.
// With it the plan starts from idx_trigger_events_trigger_occurred_id.
const runTriggerChatsSQL = "r.chat_id IN (SELECT te.chat_id FROM trigger_events te WHERE te.trigger_id = ? AND te.chat_id IS NOT NULL)"

// runWorkflowChatsSQL narrows the runs to a user's chats of some workflows.
// Like runTriggerChatsSQL it changes no result, only the plan: it is
// runRowsSQL's own workflow_name, read from the chat and its root workflow
// alone. Without it, and with archived runs counted, the filter on
// r.workflow_name computes the view's row of every chat the user owns, which
// runs past a request's time limit on an account full of automations' runs.
const runWorkflowChatsSQL = `r.chat_id IN (
    SELECT wc.id FROM chats wc LEFT JOIN workflows ww ON ww.id = wc.workflow_id
    WHERE wc.user_id = ? AND COALESCE(ww.workflow_name, wc.workflow_name, '') = ANY(?)`

// These keep the newest ArchivedRunsSearched of a workflow's or an
// automation's runs. The view computes a row of each run it is given before the
// page is cut, so without this a list costs what its workflow ever ran: many
// seconds for tens of thousands of runs, against about one for the newest 1,000.
const (
	runWorkflowNewestSQL = ` ORDER BY GREATEST(wc.last_active, ww.completed_at, ww.worker_started_at, ww.worker_stopped_at) DESC NULLS LAST, wc.id DESC LIMIT ?)`
	runTriggerNewestSQL  = `r.chat_id IN (SELECT te.chat_id FROM trigger_events te WHERE te.trigger_id = ? AND te.chat_id IS NOT NULL ORDER BY te.occurred_at DESC, te.id DESC LIMIT ?)`
)

// ArchivedRunsSearched is how many of a workflow's or an automation's newest
// runs a last-active list that counts archived ones looks through (list_runs).
// Its other filters, a state for one, apply within them.
const ArchivedRunsSearched = 1000

// whereArchivedRunsOf narrows a list that counts archived runs to those of the
// filters' automation or workflows. An end user's list is not cut: the newest
// runs can all be somebody else's, and theirs are few.
func whereArchivedRunsOf(q *bun.SelectQuery, filters core.RunListFilters) *bun.SelectQuery {
	if !filters.IncludeArchived {
		return q
	}
	newest := filters.ByLastActive && filters.EndUserID == nil
	if filters.TriggerID != nil {
		if newest {
			q = q.Where(runTriggerNewestSQL, *filters.TriggerID, ArchivedRunsSearched)
		}
		return q
	}
	if len(filters.Workflows) == 0 {
		return q
	}
	workflows := pgdialect.Array(filters.Workflows)
	if newest {
		return q.Where(runWorkflowChatsSQL+runWorkflowNewestSQL, filters.UserID, workflows, ArchivedRunsSearched)
	}
	return q.Where(runWorkflowChatsSQL+")", filters.UserID, workflows)
}

var runRowColumns = columnsOf[runRow]("r")

// runPageColumns are runRow's columns of a cut page (listRunsQuery).
var runPageColumns = columnsOf[runRow]("p")

// selectRuns selects runRow's columns over the runs of userID, narrowed to
// the children of parentChatID when it is set.
func selectRuns(db orm.Context, userID string, parentChatID *string, distinctOn string) *bun.SelectQuery {
	rowsSQL, args := runRowsSQL, []any{userID}
	if parentChatID != nil {
		rowsSQL += runChildOfSQL
		args = append(args, *parentChatID)
	}
	q := db.Bun().NewSelect().TableExpr("("+rowsSQL+") AS r", args...)
	if distinctOn != "" {
		q = q.DistinctOn(distinctOn)
	}
	return q.ColumnExpr(runRowColumns)
}

// whereProjectAndWorkflows applies the filters both run list queries share:
// the projects, the workflows and the org.
func whereProjectAndWorkflows(q *bun.SelectQuery, filters core.RunListFilters) *bun.SelectQuery {
	q = whereProjects(q, "r.project_id", filters)
	if len(filters.Workflows) > 0 {
		q = q.Where("r.workflow_name = ANY(?)", pgdialect.Array(filters.Workflows))
	}
	// A run's org is its chat's (workflows_inherit_chat_org).
	return whereRunOrg(q, "r.org_id", filters.Org)
}

// projectSet is the union of filters.ProjectID and filters.ProjectIDs; nil
// is every project.
func projectSet(filters core.RunListFilters) []string {
	if filters.ProjectID == nil && len(filters.ProjectIDs) == 0 {
		return nil
	}
	ids := make([]string, 0, len(filters.ProjectIDs)+1)
	if filters.ProjectID != nil {
		ids = append(ids, *filters.ProjectID)
	}
	return append(ids, filters.ProjectIDs...)
}

// whereProjects narrows column to the filters' projects, if they name any.
func whereProjects(q *bun.SelectQuery, column string, filters core.RunListFilters) *bun.SelectQuery {
	ids := projectSet(filters)
	switch len(ids) {
	case 0:
		return q
	case 1:
		return q.Where("? = ?", bun.Ident(column), ids[0])
	default:
		return q.Where("? = ANY(?)", bun.Ident(column), pgdialect.Array(ids))
	}
}

// whereRunOrg narrows column to org (whereOrg); nil is every org.
func whereRunOrg(q *bun.SelectQuery, column string, org *core.OrgScope) *bun.SelectQuery {
	if org != nil {
		whereOrg(column, org)(q)
	}
	return q
}

// whereRunOrgs narrows column to a set of orgs; nil is every org, and an empty
// set none.
func whereRunOrgs(q *bun.SelectQuery, column string, orgs *core.ChatOrgs) *bun.SelectQuery {
	if orgs == nil {
		return q
	}
	return q.Where("(? = ANY(?::text[]) OR (? AND ? IS NULL))",
		bun.Ident(column), pgdialect.Array(append([]string{}, orgs.IDs...)), orgs.Unassigned, bun.Ident(column))
}

// listRunLogOrgsSQL steps through idx_chats_user_org and idx_triggers_user_org
// from one org to the next, so it costs a lookup per org and not per row.
const listRunLogOrgsSQL = `
WITH RECURSIVE of_chats AS (
    (SELECT org_id FROM chats WHERE user_id = ?0 AND org_id IS NOT NULL ORDER BY org_id LIMIT 1)
    UNION ALL
    SELECT (SELECT c.org_id FROM chats c WHERE c.user_id = ?0 AND c.org_id > of_chats.org_id ORDER BY c.org_id LIMIT 1)
    FROM of_chats WHERE of_chats.org_id IS NOT NULL
), of_triggers AS (
    (SELECT org_id FROM triggers WHERE user_id = ?0 AND org_id IS NOT NULL ORDER BY org_id LIMIT 1)
    UNION ALL
    SELECT (SELECT t.org_id FROM triggers t WHERE t.user_id = ?0 AND t.org_id > of_triggers.org_id ORDER BY t.org_id LIMIT 1)
    FROM of_triggers WHERE of_triggers.org_id IS NOT NULL
)
SELECT org_id FROM of_chats WHERE org_id IS NOT NULL
UNION
SELECT org_id FROM of_triggers WHERE org_id IS NOT NULL
ORDER BY org_id LIMIT ?1`

// ListRunLogOrgs returns up to limit orgs the rows of a user's run log can be
// of, each once: the orgs of their chats (a run's) and of their triggers (an
// unlaunched event's).
func ListRunLogOrgs(ctx context.Context, db orm.Context, userID string, limit int) ([]string, error) {
	var orgs []string
	if err := db.Bun().NewRaw(listRunLogOrgsSQL, userID, limit).Scan(ctx, &orgs); err != nil {
		return nil, fmt.Errorf("failed to list the orgs of a user's run log: %w", err)
	}
	return orgs, nil
}

// ListRuns returns up to filters.Limit runs, newest first (or most recently
// active first, with ByLastActive), and whether more follow.
func ListRuns(ctx context.Context, db orm.Context, filters core.RunListFilters) ([]*core.RunListItem, bool, error) {
	if filters.UserID == "" {
		return nil, false, fmt.Errorf("user ID cannot be empty")
	}
	limit := filters.Limit
	if limit <= 0 {
		return nil, false, fmt.Errorf("limit must be positive")
	}
	if filters.ByLastActive && filters.After != nil {
		return nil, false, fmt.Errorf("a page cursor cannot be combined with last-active ordering")
	}

	var rows []runPageRow
	if err := listRunsQuery(db, filters).Scan(ctx, &rows); err != nil {
		return nil, false, fmt.Errorf("failed to list runs: %w", err)
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	base := make([]runRow, len(rows))
	for i, row := range rows {
		base[i] = row.runRow
	}
	items := runItems(base)
	for i, row := range rows {
		items[i].LastActivityAt = row.LastActivityAt
	}
	return items, hasMore, nil
}

// runPageRow is a row of ListRuns' page: the run, and its last activity
// with its newest message counted (runPageSQL).
type runPageRow struct {
	runRow
	LastActivityAt time.Time `bun:"last_activity_at"`
}

// runPageSQL is a page row's last activity: its activity_at, or its newest
// message when that is later. It is read for the rows of the page alone,
// after the page is cut, one probe of idx_messages_chat_created_at each (max
// is planned as that index's first entry), so it costs at most Limit+1
// probes whatever the account holds. Ordered by it instead, the list would
// probe every chat the account owns: 185k on the heaviest one.
const runPageSQL = `GREATEST(p.activity_at, (SELECT max(m.created_at) FROM messages m WHERE m.chat_id = p.chat_id)) AS last_activity_at`

// runListOrder is the run list's order over the rows aliased alias.
func runListOrder(q *bun.SelectQuery, alias string, byLastActive bool) *bun.SelectQuery {
	if byLastActive {
		q = q.OrderExpr(alias + ".activity_at DESC NULLS LAST")
	}
	return q.OrderExpr(alias + ".created_at DESC, " + alias + ".chat_id DESC")
}

// listRunsQuery selects ListRuns' page of filters, and one row more, each
// with its last activity (runPageSQL).
func listRunsQuery(db orm.Context, filters core.RunListFilters) *bun.SelectQuery {
	page := listRunsPageQuery(db, filters)
	q := db.Bun().NewSelect().TableExpr("(?) AS p", page).ColumnExpr(runPageColumns).ColumnExpr(runPageSQL)
	return runListOrder(q, "p", filters.ByLastActive)
}

// listRunsPageQuery selects the rows of ListRuns' page, and one row more.
func listRunsPageQuery(db orm.Context, filters core.RunListFilters) *bun.SelectQuery {
	q := selectRuns(db, filters.UserID, filters.ParentChatID, "")
	if !filters.IncludeArchived {
		// The predicate of idx_chats_user_live_last_active, as ListChats sends
		// it: Postgres does not use that index for IS DISTINCT FROM.
		q = q.Where("r.chat_state <> ?", core.ChatStateArchived)
	}
	q = whereProjectAndWorkflows(q, filters)
	q = whereArchivedRunsOf(q, filters)
	q = whereRunOrgs(q, "r.org_id", filters.Orgs)
	if filters.TriggerID != nil {
		q = q.Where("r.trigger_id = ?", *filters.TriggerID).Where(runTriggerChatsSQL, *filters.TriggerID)
	}
	if filters.EndUserID != nil {
		q = q.Where(runEndUserChatsSQL, *filters.EndUserID)
	}
	// A chat with no launch event is an interactive start, as ListChats
	// treats it. With no kind named, builder test runs are left out: they are
	// scratch runs from the workflow builder, not the user's real history.
	// Asking for 'builder.test' explicitly (the Runs "Tests" filter) brings
	// them back.
	if len(filters.LaunchKinds) == 0 {
		q = q.Where("COALESCE(r.launch_kind, 'chat.start') <> 'builder.test'")
	} else {
		q = q.Where("COALESCE(r.launch_kind, 'chat.start') = ANY(?)", pgdialect.Array(filters.LaunchKinds))
	}
	if len(filters.DisplayStates) > 0 {
		states := make([]int32, len(filters.DisplayStates))
		for i, st := range filters.DisplayStates {
			states[i] = int32(st)
		}
		q = q.Where("r.display_state = ANY(?)", pgdialect.Array(states))
		if narrowed, args := runStateChatsSQL(filters.UserID, filters.DisplayStates); narrowed != "" {
			q = q.Where(narrowed, args...)
		}
	}
	if filters.StartedAfter != nil {
		q = q.Where("r.created_at >= ?", *filters.StartedAfter)
	}
	if filters.StartedBefore != nil {
		q = q.Where("r.created_at < ?", *filters.StartedBefore)
	}
	if filters.Query != nil {
		q = q.Where("position(lower(?) in lower(r.title)) > 0", *filters.Query)
	}
	if filters.After != nil {
		q = q.Where("(r.created_at, r.chat_id) < (?, ?)", filters.After.CreatedAt, filters.After.ChatID)
	}
	// One extra row tells us whether another page exists without a count.
	return runListOrder(q, "r", filters.ByLastActive).Limit(int64(filters.Limit + 1))
}

// LastRunPerWorkflow returns each workflow name's newest run, ordered by
// workflow name. Only UserID, Org, ProjectID, ProjectIDs and Workflows of
// the filters apply.
// Archived runs count: an automation archives each run it finishes
// successfully, so leaving them out would make a healthy automation's
// workflow read as never having run.
func LastRunPerWorkflow(ctx context.Context, db orm.Context, filters core.RunListFilters) ([]*core.RunListItem, error) {
	items, err := LastRunPerWorkflowAndOrg(ctx, db, filters)
	if err != nil {
		return nil, err
	}
	return core.NewestRunPerWorkflow(items), nil
}

// LastRunPerWorkflowAndOrg returns the newest run of each (workflow name,
// org) pair, under LastRunPerWorkflow's filters: the candidates a caller
// narrows to the orgs a person may still see before it picks each
// workflow's newest (core.NewestRunPerWorkflow). Picking per workflow first
// would let a newer run of an org they left hide an older one they may see.
// A person is in few orgs, so this is a few rows per workflow.
func LastRunPerWorkflowAndOrg(ctx context.Context, db orm.Context, filters core.RunListFilters) ([]*core.RunListItem, error) {
	if filters.UserID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	q := selectRuns(db, filters.UserID, nil, "r.workflow_name, r.org_id").
		Where("r.launch_kind IS DISTINCT FROM 'builder.test'").
		Where("r.workflow_name <> ''")
	q = whereProjectAndWorkflows(q, filters).
		OrderExpr("r.workflow_name, r.org_id, r.created_at DESC, r.chat_id DESC")

	var rows []runRow
	if err := q.Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("failed to list last run per workflow: %w", err)
	}
	return runItems(rows), nil
}

// ListUnlaunchedTriggerEvents returns up to filters.Limit of the caller's
// trigger events that started no run — a stored trigger's firing that was
// skipped or could not start — newest first by (occurred_at, id), and whether
// more follow. It is the run log's second half: the same filters as ListRuns
// where an event has the column (project, workflow, trigger, kind, time,
// the trigger's name for Query), and the same keyset shape, so a caller
// merges one page of each into one time-ordered page.
//
// An event has no display state, title or parent, so DisplayStates or
// ParentChatID set means no event can match: it returns none. An event
// whose trigger was deleted (trigger_id cleared) has no project or workflow
// to show or filter by, and is left out. Driven by
// idx_trigger_events_unlaunched.
func ListUnlaunchedTriggerEvents(ctx context.Context, db orm.Context, filters core.RunListFilters) ([]*core.UnlaunchedTriggerEvent, bool, error) {
	if filters.UserID == "" {
		return nil, false, fmt.Errorf("user ID cannot be empty")
	}
	limit := filters.Limit
	if limit <= 0 {
		return nil, false, fmt.Errorf("limit must be positive")
	}
	if len(filters.DisplayStates) > 0 || filters.ParentChatID != nil {
		return nil, false, nil
	}

	q := db.Bun().NewSelect().
		TableExpr("trigger_events AS te").
		Join("JOIN triggers AS t ON t.id = te.trigger_id AND t.user_id = te.user_id").
		ColumnExpr("te.id, te.trigger_id, t.name AS trigger_name, t.workflow AS workflow_name").
		ColumnExpr("COALESCE(t.workflow_trigger, '') AS workflow_trigger, t.project_id, te.kind").
		ColumnExpr("te.occurred_at, te.outcome, te.outcome_detail, t.org_id").
		Where("te.user_id = ?", filters.UserID).
		Where("te.outcome IN (?, ?)", core.TriggerEventSkipped, core.TriggerEventFailed).
		Where("te.chat_id IS NULL")
	q = whereProjects(q, "t.project_id", filters)
	if len(filters.Workflows) > 0 {
		q = q.Where("t.workflow = ANY(?)", pgdialect.Array(filters.Workflows))
	}
	// An event's org is its trigger's: the org-scoped run log lists only
	// that org's events (with the caller's unassigned ones in their default).
	q = whereRunOrg(q, "t.org_id", filters.Org)
	q = whereRunOrgs(q, "t.org_id", filters.Orgs)
	if filters.TriggerID != nil {
		q = q.Where("te.trigger_id = ?", *filters.TriggerID)
	}
	// As ListRuns: with no kind named, builder test firings stay out.
	if len(filters.LaunchKinds) == 0 {
		q = q.Where("te.kind <> 'builder.test'")
	} else {
		q = q.Where("te.kind = ANY(?)", pgdialect.Array(filters.LaunchKinds))
	}
	if filters.StartedAfter != nil {
		q = q.Where("te.occurred_at >= ?", *filters.StartedAfter)
	}
	if filters.StartedBefore != nil {
		q = q.Where("te.occurred_at < ?", *filters.StartedBefore)
	}
	if filters.Query != nil {
		q = q.Where("position(lower(?) in lower(t.name)) > 0", *filters.Query)
	}
	if filters.After != nil {
		q = q.Where("(te.occurred_at, te.id) < (?, ?)", filters.After.CreatedAt, filters.After.ChatID)
	}
	q = q.OrderExpr("te.occurred_at DESC, te.id DESC").Limit(int64(limit + 1))

	var rows []unlaunchedEventRow
	if err := q.Scan(ctx, &rows); err != nil {
		return nil, false, fmt.Errorf("failed to list unlaunched trigger events: %w", err)
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	events := make([]*core.UnlaunchedTriggerEvent, len(rows))
	for i, row := range rows {
		events[i] = &core.UnlaunchedTriggerEvent{
			ID:              row.ID,
			TriggerID:       row.TriggerID,
			TriggerName:     row.TriggerName,
			WorkflowName:    row.WorkflowName,
			WorkflowTrigger: row.WorkflowTrigger,
			ProjectID:       row.ProjectID,
			Kind:            row.Kind,
			OccurredAt:      row.OccurredAt,
			Outcome:         core.TriggerEventOutcome(row.Outcome),
			OutcomeDetail:   row.OutcomeDetail,
			OrgID:           row.OrgID,
		}
	}
	return events, hasMore, nil
}

type unlaunchedEventRow struct {
	ID              string    `bun:"id"`
	TriggerID       string    `bun:"trigger_id"`
	TriggerName     string    `bun:"trigger_name"`
	WorkflowName    string    `bun:"workflow_name"`
	WorkflowTrigger string    `bun:"workflow_trigger"`
	ProjectID       string    `bun:"project_id"`
	Kind            string    `bun:"kind"`
	OccurredAt      time.Time `bun:"occurred_at"`
	Outcome         string    `bun:"outcome"`
	OutcomeDetail   string    `bun:"outcome_detail"`
	OrgID           *string   `bun:"org_id"`
}

// runRow is one row of runRowsSQL.
type runRow struct {
	ChatID          string                   `bun:"chat_id"`
	RunID           string                   `bun:"run_id"`
	Title           string                   `bun:"title"`
	ProjectID       string                   `bun:"project_id"`
	CreatedAt       time.Time                `bun:"created_at"`
	LastActive      time.Time                `bun:"last_active"`
	ActivityAt      time.Time                `bun:"activity_at"`
	CompletedAt     *time.Time               `bun:"completed_at"`
	FailureDetail   *string                  `bun:"failure_detail"`
	WorkflowName    string                   `bun:"workflow_name"`
	Outcome         *string                  `bun:"outcome"`
	RunOutcome      *string                  `bun:"run_outcome"`
	RootState       *core.WorkflowState      `bun:"root_state"`
	RootStopReason  *core.WorkflowStopReason `bun:"root_stop_reason"`
	Activity        int32                    `bun:"activity"`
	LaunchKind      *string                  `bun:"launch_kind"`
	TriggerID       *string                  `bun:"trigger_id"`
	TriggerName     *string                  `bun:"trigger_name"`
	ActiveDaemonID  *string                  `bun:"active_daemon_id"`
	DisplayState    int32                    `bun:"display_state"`
	ChatState       *core.ChatState          `bun:"chat_state"`
	ParentChatID    string                   `bun:"parent_chat_id"`
	ParentChatTitle *string                  `bun:"parent_chat_title"`
	// OrgID is the run's chat's org, read only to filter (RunListFilters.Org).
	OrgID *string `bun:"org_id"`
}

func runItems(rows []runRow) []*core.RunListItem {
	items := make([]*core.RunListItem, len(rows))
	for i, row := range rows {
		item := &core.RunListItem{
			RunID:           row.RunID,
			ChatID:          row.ChatID,
			Title:           row.Title,
			ProjectID:       row.ProjectID,
			WorkflowName:    row.WorkflowName,
			CreatedAt:       row.CreatedAt,
			LastActive:      row.LastActive,
			CompletedAt:     row.CompletedAt,
			FailureDetail:   deref(row.FailureDetail),
			Outcome:         deref(row.Outcome),
			RunOutcome:      deref(row.RunOutcome),
			Activity:        int(row.Activity),
			DisplayState:    core.RunDisplayState(row.DisplayState),
			LaunchKind:      deref(row.LaunchKind),
			TriggerID:       deref(row.TriggerID),
			TriggerName:     deref(row.TriggerName),
			DaemonID:        deref(row.ActiveDaemonID),
			ParentChatID:    row.ParentChatID,
			ParentChatTitle: deref(row.ParentChatTitle),
			Archived:        row.ChatState != nil && *row.ChatState == core.ChatStateArchived,
			OrgID:           row.OrgID,
		}
		// The zero status when the chat has no root workflow row yet: the
		// join leaves both halves NULL.
		if row.RootState != nil {
			item.RootStatus.State = *row.RootState
			if row.RootStopReason != nil {
				item.RootStatus.StopReason = *row.RootStopReason
			}
		}
		items[i] = item
	}
	return items
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
