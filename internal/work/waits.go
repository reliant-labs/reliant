// Copyright (c) 2026 Reliant Labs

package work

import (
	"context"
	"fmt"
	"slices"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/store"
)

// departedWaitUsers is who open waits name that has left the org. Such a wait
// asks any member, so it is never left with nobody.
func (s *service) departedWaitUsers(ctx context.Context, orgID string) ([]string, error) {
	var named []string
	err := s.deps.DB.Bun().NewRaw(`SELECT DISTINCT on_user_id FROM work_waits
		WHERE org_id = ? AND cleared_at IS NULL AND on_user_id IS NOT NULL`, orgID).Scan(ctx, &named)
	if err != nil {
		return nil, fmt.Errorf("work: list who is waited on: %w", err)
	}
	return slices.DeleteFunc(named, func(userID string) bool { return s.isMember(ctx, userID, orgID) }), nil
}

// asks is the condition, on a work_waits row named w, that it asks userID: it
// names them, or nobody, or someone who has left.
func asks(w, userID string, departed []string) (string, []any) {
	cond := w + ".kind IN ('person', 'attempts') AND (" + w + ".on_user_id IS NULL OR " + w + ".on_user_id = ?"
	args := []any{userID}
	if len(departed) > 0 {
		cond += " OR " + w + ".on_user_id IN (?)"
		args = append(args, bun.List(departed))
	}
	return cond + ")", args
}

// failures is why role is blocked on a task: the failed and lapsed claims in
// a row that still count, newest first. A done claim ends the run of them; a
// released one neither counts nor ends it.
func (s *service) failures(ctx context.Context, orgID, taskID, role string) (int32, []string, error) {
	claims, err := rows[store.WorkClaim](ctx, s.deps.DB, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("org_id = ?", orgID).Where("task_id = ?", taskID).Where("role = ?", role).
			Where("state IN ('failed', 'lapsed')").
			Where(`fence > (SELECT COALESCE(max(boundary.fence), 0) FROM work_claims boundary
				WHERE boundary.org_id = ? AND boundary.task_id = ? AND boundary.role = ?
				AND (boundary.state = 'done' OR boundary.counts_against_limit = false))`, orgID, taskID, role).
			OrderExpr("fence DESC")
	})
	if err != nil {
		return 0, nil, err
	}
	var n int32
	var reasons []string
	for _, c := range claims {
		state := ClaimState(c.State)
		if state == ClaimDone || (c.CountsAgainstLimit != nil && !*c.CountsAgainstLimit) {
			break
		}
		if state != ClaimFailed && state != ClaimLapsed {
			continue
		}
		n++
		if len(reasons) < MaxFailedAttempts {
			reasons = append(reasons, c.Reason)
		}
	}
	return n, reasons, nil
}

// waitsFrom is rows as Waits, in order, with the tasks they wait on.
func (s *service) waitsFrom(ctx context.Context, orgID string, in []*store.WorkWait, lanes map[string]*store.WorkLane) ([]Wait, error) {
	var onTasks []string
	for _, r := range in {
		if r.OnTaskID != nil {
			onTasks = append(onTasks, *r.OnTaskID)
		}
	}
	refs, err := s.taskRefs(ctx, orgID, onTasks, lanes)
	if err != nil {
		return nil, err
	}
	gone := map[string]bool{}
	out := make([]Wait, 0, len(in))
	for _, r := range in {
		w := Wait{
			ID: r.ID, TaskID: r.TaskID, Kind: WaitKind(r.Kind), OnTask: refs[deref(r.OnTaskID)], OnUserID: deref(r.OnUserID),
			Role: deref(r.Role), Note: r.Note,
			CreatedBy: Author{Kind: ActorKind(r.CreatedByKind), UserID: r.CreatedByUserID, WorkflowName: r.CreatedByWorkflow},
			CreatedAt: r.CreatedAt, ClearedAt: r.ClearedAt,
		}
		if r.ClearedAt != nil {
			w.ClearedBy = &Author{Kind: ActorKind(deref(r.ClearedByKind)), UserID: r.ClearedByUserID}
		} else if w.OnUserID != "" {
			left, known := gone[w.OnUserID]
			if !known {
				left = !s.isMember(ctx, w.OnUserID, orgID)
				gone[w.OnUserID] = left
			}
			if left {
				w.OnUserID = ""
			}
		}
		if w.Kind == WaitAttempts && r.ClearedAt == nil {
			if w.FailureCount, w.FailureReasons, err = s.failures(ctx, orgID, r.TaskID, w.Role); err != nil {
				return nil, err
			}
		}
		out = append(out, w)
	}
	return out, nil
}

func (s *service) wait(ctx context.Context, orgID string, r *store.WorkWait) (Wait, error) {
	lanes, err := s.lanesByID(ctx, orgID)
	if err != nil {
		return Wait{}, err
	}
	out, err := s.waitsFrom(ctx, orgID, []*store.WorkWait{r}, lanes)
	if err != nil {
		return Wait{}, err
	}
	return out[0], nil
}

// ListWaits implements Service. A finished task's waits ask nothing of
// anyone, and are left out.
func (s *service) ListWaits(ctx context.Context, actor Actor, in ListWaitsInput) (WaitPage, error) {
	if err := s.admit(ctx, actor); err != nil {
		return WaitPage{}, err
	}
	p, err := pageOf(in.Page)
	if err != nil {
		return WaitPage{}, err
	}
	const from = `FROM work_waits w
		JOIN work_tasks t ON t.org_id = w.org_id AND t.id = w.task_id
		JOIN work_lanes l ON l.org_id = t.org_id AND l.id = t.lane_id
		WHERE w.org_id = ? AND w.cleared_at IS NULL AND l.category NOT IN ('done', 'dropped')`
	where, args := "", []any{actor.OrgID}
	if in.Scope == WaitsMine || in.Scope == WaitsOthers {
		departed, err := s.departedWaitUsers(ctx, actor.OrgID)
		if err != nil {
			return WaitPage{}, err
		}
		var more []any
		if in.Scope == WaitsMine {
			var cond string
			cond, more = asks("w", actor.UserID, departed)
			where = " AND " + cond
		} else {
			// The other tasks: none of the task's waits asks the actor.
			var cond string
			cond, more = asks("m", actor.UserID, departed)
			where = ` AND NOT EXISTS (SELECT 1 FROM work_waits m WHERE m.org_id = w.org_id AND m.task_id = w.task_id
				AND m.cleared_at IS NULL AND ` + cond + ")"
		}
		args = append(args, more...)
	} else if in.Scope != WaitsAll {
		return WaitPage{}, invalid("scope", "all, mine or others")
	}
	var total, tasks int64
	if err := s.deps.DB.Bun().NewRaw("SELECT count(*), count(DISTINCT w.task_id) "+from+where, args...).Scan(ctx, &total, &tasks); err != nil {
		return WaitPage{}, fmt.Errorf("work: count waits: %w", err)
	}
	var ids []string
	if err := s.deps.DB.Bun().NewRaw("SELECT w.id "+from+where+
		" ORDER BY t.priority_rank, t.position, t.number, w.created_at, w.id LIMIT ? OFFSET ?",
		append(args, p.limit, p.offset)...).Scan(ctx, &ids); err != nil {
		return WaitPage{}, fmt.Errorf("work: list waits: %w", err)
	}
	out := WaitPage{Waits: []Wait{}, TaskCount: int32(tasks), PageResult: p.result(len(ids), total)}
	if len(ids) == 0 {
		return out, nil
	}
	found, err := rows[store.WorkWait](ctx, s.deps.DB, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("org_id = ?", actor.OrgID).Where("id IN (?)", bun.List(ids))
	})
	if err != nil {
		return WaitPage{}, err
	}
	byID := map[string]*store.WorkWait{}
	taskIDs := make([]string, 0, len(found))
	for _, w := range found {
		byID[w.ID] = w
		taskIDs = append(taskIDs, w.TaskID)
	}
	ordered := make([]*store.WorkWait, 0, len(ids))
	for _, id := range ids {
		if w := byID[id]; w != nil {
			ordered = append(ordered, w)
		}
	}
	lanes, err := s.lanesByID(ctx, actor.OrgID)
	if err != nil {
		return WaitPage{}, err
	}
	if out.Waits, err = s.waitsFrom(ctx, actor.OrgID, ordered, lanes); err != nil {
		return WaitPage{}, err
	}
	refs, err := s.taskRefs(ctx, actor.OrgID, taskIDs, lanes)
	if err != nil {
		return WaitPage{}, err
	}
	for i := range out.Waits {
		out.Waits[i].Task = refs[out.Waits[i].TaskID]
	}
	return out, nil
}

// openWaits is how many things the task waits on.
func (s *service) openWaits(ctx context.Context, orgID, taskID string) (int64, error) {
	return store.CountWorkWait(ctx, s.deps.DB, orm.WhereEq(store.WorkWaitFieldOrgID, orgID), orm.WhereEq(store.WorkWaitFieldTaskID, taskID),
		orm.WhereIsNull(store.WorkWaitFieldClearedAt))
}

// waitsOn reports whether from waits on to, directly or through other open
// task waits.
func (s *service) waitsOn(ctx context.Context, orgID, from, to string) (bool, error) {
	var found bool
	err := s.deps.DB.QueryRow(ctx, `WITH RECURSIVE ahead(id) AS (
			SELECT on_task_id FROM work_waits WHERE org_id = $1 AND task_id = $2 AND cleared_at IS NULL AND on_task_id IS NOT NULL
			UNION
			SELECT w.on_task_id FROM work_waits w JOIN ahead a ON w.task_id = a.id
			WHERE w.org_id = $1 AND w.cleared_at IS NULL AND w.on_task_id IS NOT NULL
		) SELECT EXISTS (SELECT 1 FROM ahead WHERE id = $3)`, orgID, from, to).Scan(&found)
	if err != nil {
		return false, fmt.Errorf("work: follow task waits: %w", err)
	}
	return found, nil
}

// insertWait writes an open wait and its event.
func (s *service) insertWait(ctx context.Context, actor Actor, w *store.WorkWait, onNumber int64) error {
	w.ID, w.OrgID, w.CreatedAt = newID(), actor.OrgID, s.now()
	w.CreatedByKind, w.CreatedByUserID, w.CreatedByRunID, w.CreatedByWorkflow = string(actor.Kind), actor.UserID, actor.RunID, actor.WorkflowName
	if err := store.CreateWorkWait(ctx, s.deps.DB, w); err != nil {
		if orm.IsUniqueViolation(err) {
			return refuse(ErrDuplicate, "the task is already waiting on that")
		}
		return fmt.Errorf("work: add wait: %w", err)
	}
	return s.record(ctx, actor, onTask(w.TaskID), EventTaskWaitingChanged, TaskWaitingChangedData{
		Change: WaitAdded, Kind: WaitKind(w.Kind), OnTaskNumber: onNumber, OnUserID: deref(w.OnUserID), Role: deref(w.Role),
	})
}

// AddWait implements Service.
func (s *service) AddWait(ctx context.Context, actor Actor, in AddWaitInput) (Wait, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Wait{}, err
	}
	actor = s.named(ctx, actor)
	note, err := checkText("note", in.Note, in.Kind == WaitCondition, maxNote)
	if err != nil {
		return Wait{}, err
	}
	switch in.Kind {
	case WaitTask:
		if in.OnTaskID == "" || in.OnUserID != "" {
			return Wait{}, invalid("on_task_id", "a task wait names a task")
		}
		if in.OnTaskID == in.TaskID {
			return Wait{}, refuse(ErrCycle, "a task cannot wait on itself")
		}
	case WaitPerson:
		if in.OnTaskID != "" {
			return Wait{}, invalid("on_task_id", "only a task wait names a task")
		}
		if in.OnUserID != "" {
			if err := s.requireMember(ctx, "on_user_id", in.OnUserID, actor.OrgID); err != nil {
				return Wait{}, err
			}
		}
	case WaitCondition:
		if in.OnTaskID != "" || in.OnUserID != "" {
			return Wait{}, invalid("kind", "a condition names no task or person")
		}
	default:
		return Wait{}, invalid("kind", "task, person or condition")
	}
	var added *store.WorkWait
	err = s.tx(ctx, func(ctx context.Context) error {
		if in.Kind == WaitTask {
			if err := s.shareBoard(ctx, actor.OrgID); err != nil {
				return err
			}
			if err := s.lockWaits(ctx, actor.OrgID); err != nil {
				return err
			}
		}
		if _, err := s.lockTask(ctx, actor.OrgID, in.TaskID); err != nil {
			return err
		}
		if err := s.roomForWait(ctx, actor, in.TaskID); err != nil {
			return err
		}
		added = &store.WorkWait{TaskID: in.TaskID, Kind: string(in.Kind), OnUserID: nullable(in.OnUserID), Note: note}
		var onNumber int64
		if in.Kind == WaitTask {
			// Held so it cannot finish between the check and the wait.
			on, err := row[store.WorkTask](ctx, s.deps.DB, actor.OrgID, in.OnTaskID, "task", "SHARE")
			if err != nil {
				return err
			}
			lanes, err := s.lanesByID(ctx, actor.OrgID)
			if err != nil {
				return err
			}
			if l := lanes[on.LaneID]; l != nil && finished(Category(l.Category)) {
				return refuse(ErrConflict, fmt.Sprintf("T-%d is already %s", on.Number, l.Category))
			}
			cycle, err := s.waitsOn(ctx, actor.OrgID, on.ID, in.TaskID)
			if err != nil {
				return err
			}
			if cycle {
				return refuse(ErrCycle, fmt.Sprintf("T-%d already waits on this task", on.Number))
			}
			added.OnTaskID, onNumber = &on.ID, on.Number
		}
		return s.insertWait(ctx, actor, added, onNumber)
	})
	if err != nil {
		return Wait{}, err
	}
	return s.wait(ctx, actor.OrgID, added)
}

// settleTaskWaits clears the waits on tasks that have just finished.
func (s *service) settleTaskWaits(ctx context.Context, orgID string, done []*store.WorkTask) error {
	if len(done) == 0 {
		return nil
	}
	numbers := map[string]int64{}
	ids := make([]string, len(done))
	for i, t := range done {
		ids[i], numbers[t.ID] = t.ID, t.Number
	}
	var cleared []struct {
		TaskID   string `bun:"task_id"`
		OnTaskID string `bun:"on_task_id"`
	}
	err := s.deps.DB.Bun().NewRaw(`UPDATE work_waits SET cleared_at = ?, cleared_by_kind = 'system'
		WHERE org_id = ? AND on_task_id IN (?) AND cleared_at IS NULL RETURNING task_id, on_task_id`,
		s.now(), orgID, bun.List(ids)).Scan(ctx, &cleared)
	if err != nil {
		return fmt.Errorf("work: clear the waits on finished tasks: %w", err)
	}
	for _, c := range cleared {
		if err := s.record(ctx, system(orgID), onTask(c.TaskID), EventTaskWaitingChanged,
			TaskWaitingChangedData{Change: WaitCleared, Kind: WaitTask, OnTaskNumber: numbers[c.OnTaskID]}); err != nil {
			return err
		}
	}
	return nil
}

// openWait reads the org's wait and locks its task; a cleared wait is
// refused.
func (s *service) openWait(ctx context.Context, orgID, waitID string) (*store.WorkWait, *store.WorkTask, error) {
	w, err := row[store.WorkWait](ctx, s.deps.DB, orgID, waitID, "wait", "")
	if err != nil {
		return nil, nil, err
	}
	t, err := s.lockTask(ctx, orgID, w.TaskID)
	if err != nil {
		return nil, nil, err
	}
	// Read again now that the task is held.
	if w, err = row[store.WorkWait](ctx, s.deps.DB, orgID, waitID, "wait", "NO KEY UPDATE"); err != nil {
		return nil, nil, err
	}
	if w.ClearedAt != nil {
		return nil, nil, refuse(ErrConflict, "the wait is already cleared")
	}
	return w, t, nil
}

// clear closes a wait. Clearing a role's failed attempts starts its count
// again.
func (s *service) clear(ctx context.Context, actor Actor, w *store.WorkWait, change WaitChange) error {
	now := s.now()
	w.ClearedAt, w.ClearedByUserID = &now, actor.UserID
	w.ClearedByKind = nullable(string(actor.Kind))
	if err := store.UpdateWorkWaitMasked(ctx, s.deps.DB, w, []string{
		store.WorkWaitFieldClearedAt, store.WorkWaitFieldClearedByKind, store.WorkWaitFieldClearedByUserID,
	}); err != nil {
		return fmt.Errorf("work: clear wait: %w", err)
	}
	if WaitKind(w.Kind) == WaitAttempts {
		if _, err := s.deps.DB.Exec(ctx, `UPDATE work_claims SET counts_against_limit = false
			WHERE org_id = $1 AND task_id = $2 AND role = $3 AND state <> 'active'`, w.OrgID, w.TaskID, deref(w.Role)); err != nil {
			return fmt.Errorf("work: restart the attempt count: %w", err)
		}
	}
	data := TaskWaitingChangedData{Change: change, Kind: WaitKind(w.Kind), OnUserID: deref(w.OnUserID), Role: deref(w.Role)}
	if w.OnTaskID != nil {
		on, err := row[store.WorkTask](ctx, s.deps.DB, w.OrgID, *w.OnTaskID, "task", "")
		if err != nil {
			return err
		}
		data.OnTaskNumber = on.Number
	}
	return s.record(ctx, actor, onTask(w.TaskID), EventTaskWaitingChanged, data)
}

// mayClear is who may clear a wait of this kind.
func mayClear(actor Actor, kind WaitKind) error {
	if kind == WaitPerson || kind == WaitAttempts {
		return personOnly(actor, "clear a wait on a person or on failed attempts")
	}
	return nil
}

// ClearWait implements Service.
func (s *service) ClearWait(ctx context.Context, actor Actor, waitID string) (Wait, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Wait{}, err
	}
	actor = s.named(ctx, actor)
	var cleared *store.WorkWait
	err := s.tx(ctx, func(ctx context.Context) error {
		w, _, err := s.openWait(ctx, actor.OrgID, waitID)
		if err != nil {
			return err
		}
		if err := mayClear(actor, WaitKind(w.Kind)); err != nil {
			return err
		}
		cleared = w
		return s.clear(ctx, actor, w, WaitCleared)
	})
	if err != nil {
		return Wait{}, err
	}
	return s.wait(ctx, actor.OrgID, cleared)
}

// AnswerWait implements Service.
func (s *service) AnswerWait(ctx context.Context, actor Actor, in AnswerWaitInput) (Wait, Comment, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Wait{}, Comment{}, err
	}
	if err := personOnly(actor, "answer a wait"); err != nil {
		return Wait{}, Comment{}, err
	}
	body, err := checkText("body", in.Body, true, maxComment)
	if err != nil {
		return Wait{}, Comment{}, err
	}
	var cleared *store.WorkWait
	var comment Comment
	err = s.tx(ctx, func(ctx context.Context) error {
		w, t, err := s.openWait(ctx, actor.OrgID, in.WaitID)
		if err != nil {
			return err
		}
		if comment, err = s.insertComment(ctx, actor, onTask(t.ID), body); err != nil {
			return err
		}
		cleared = w
		return s.clear(ctx, actor, w, WaitAnswered)
	})
	if err != nil {
		return Wait{}, Comment{}, err
	}
	out, err := s.wait(ctx, actor.OrgID, cleared)
	return out, comment, err
}

// TakeOverWait implements Service.
func (s *service) TakeOverWait(ctx context.Context, actor Actor, waitID string) (ClaimResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ClaimResult{}, err
	}
	if err := personOnly(actor, "take a task over"); err != nil {
		return ClaimResult{}, err
	}
	if err := s.lapseExpired(ctx, actor.OrgID); err != nil {
		return ClaimResult{}, err
	}
	var claim *store.WorkClaim
	var already bool
	var taskID string
	err := s.tx(ctx, func(ctx context.Context) error {
		w, t, err := s.openWait(ctx, actor.OrgID, waitID)
		if err != nil {
			return err
		}
		if WaitKind(w.Kind) != WaitAttempts {
			return svcerr.FailedPrecondition("only a task blocked by failed attempts can be taken over")
		}
		taskID = t.ID
		if err := s.clear(ctx, actor, w, WaitTakenOver); err != nil {
			return err
		}
		before := assignedData(t)
		assign(t, &Assignee{Kind: AssigneePerson, ID: actor.UserID})
		if before != assignedData(t) {
			t.Version++
			if err := store.UpdateWorkTaskMasked(ctx, s.deps.DB, t, []string{
				store.WorkTaskFieldAssigneeKind, store.WorkTaskFieldAssigneeID, store.WorkTaskFieldVersion,
			}); err != nil {
				return fmt.Errorf("work: assign task: %w", err)
			}
			if err := s.record(ctx, actor, onTask(t.ID), EventTaskAssigned, assignedData(t)); err != nil {
				return err
			}
		}
		// Refused, and everything above undone, while the task waits on
		// something else.
		claim, already, err = s.claimLocked(ctx, actor, t, deref(w.Role))
		return err
	})
	if err != nil {
		return ClaimResult{}, err
	}
	return s.claimResult(ctx, actor, claim, already, taskID)
}
