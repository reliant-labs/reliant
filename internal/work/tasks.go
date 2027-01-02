// Copyright (c) 2026 Reliant Labs

package work

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/store"
)

// taskOrder is how tasks are listed and claimed: priority, then position,
// then number.
const taskOrder = "work_tasks.priority_rank ASC, work_tasks.position ASC, work_tasks.number ASC"

// positionStep is the gap left between neighbours, so a task can be placed
// between them many times before a lane is renumbered.
const positionStep = 1024

func checkPriority(p Priority) (Priority, error) {
	if p == "" {
		return PriorityNone, nil
	}
	if !slices.Contains(AllPriorities, p) {
		return "", invalid("priority", "not a priority")
	}
	return p, nil
}

// checkAssignee checks who a task is given to; nil and an empty kind are
// nobody.
func (s *service) checkAssignee(ctx context.Context, orgID string, in *Assignee) (*Assignee, error) {
	if in == nil || in.Kind == "" {
		return nil, nil
	}
	if !slices.Contains(AllAssigneeKinds, in.Kind) {
		return nil, invalid("assignee.kind", "person or agent")
	}
	id, err := checkText("assignee.id", in.ID, true, 500)
	if err != nil {
		return nil, err
	}
	if in.Kind == AssigneePerson {
		if err := s.requireMember(ctx, "assignee.id", id, orgID); err != nil {
			return nil, err
		}
	}
	return &Assignee{Kind: in.Kind, ID: id}, nil
}

func assigneeOf(t *store.WorkTask) *Assignee {
	if t.AssigneeKind == nil {
		return nil
	}
	return &Assignee{Kind: AssigneeKind(*t.AssigneeKind), ID: deref(t.AssigneeID)}
}

func assign(t *store.WorkTask, a *Assignee) {
	t.AssigneeKind, t.AssigneeID = nil, nil
	if a != nil {
		t.AssigneeKind, t.AssigneeID = nullable(string(a.Kind)), nullable(a.ID)
	}
}

func assignedData(t *store.WorkTask) TaskAssignedData {
	return TaskAssignedData{AssigneeKind: AssigneeKind(deref(t.AssigneeKind)), AssigneeID: deref(t.AssigneeID)}
}

// lastPosition is the position after the lane's last task.
func (s *service) lastPosition(ctx context.Context, orgID, laneID string) (float64, error) {
	var last float64
	err := s.deps.DB.QueryRow(ctx, `SELECT coalesce(max(position), 0) + $3 FROM work_tasks WHERE org_id = $1 AND lane_id = $2`,
		orgID, laneID, float64(positionStep)).Scan(&last)
	if err != nil {
		return 0, fmt.Errorf("work: read the lane's last position: %w", err)
	}
	return last, nil
}

// CreateTask implements Service.
func (s *service) CreateTask(ctx context.Context, actor Actor, in CreateTaskInput) (Task, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Task{}, err
	}
	actor = s.named(ctx, actor)
	title, err := checkText("title", in.Title, true, maxTitle)
	if err != nil {
		return Task{}, err
	}
	description, err := checkText("description", in.Description, false, maxDescription)
	if err != nil {
		return Task{}, err
	}
	doneWhen, err := checkText("done_when", in.DoneWhen, false, maxDescription)
	if err != nil {
		return Task{}, err
	}
	priority, err := checkPriority(in.Priority)
	if err != nil {
		return Task{}, err
	}
	tags, err := checkIDs("tag_ids", in.TagIDs)
	if err != nil {
		return Task{}, err
	}
	projects, err := checkIDs("project_ids", in.ProjectIDs)
	if err != nil {
		return Task{}, err
	}
	assignee, err := s.checkAssignee(ctx, actor.OrgID, in.Assignee)
	if err != nil {
		return Task{}, err
	}
	if err := s.requireProjects(ctx, actor, projects); err != nil {
		return Task{}, err
	}
	if err := s.seedLanes(ctx, actor.OrgID); err != nil {
		return Task{}, err
	}
	id := newID()
	err = s.tx(ctx, func(ctx context.Context) error {
		if err := s.lockBoard(ctx, actor.OrgID); err != nil {
			return err
		}
		lanes, err := s.lanes(ctx, actor.OrgID)
		if err != nil {
			return err
		}
		var lane *store.WorkLane
		// An agent's task is a proposal, wherever it asked to put it.
		if in.LaneID == "" || !actor.Person() {
			lane, err = firstLane(lanes, CategoryTriage)
		} else {
			lane, err = findLane(lanes, in.LaneID)
		}
		if err != nil {
			return err
		}
		if err := s.roomForTriageTask(ctx, actor, lanes); err != nil {
			return err
		}
		if in.GoalID != "" {
			if _, err := row[store.WorkGoal](ctx, s.deps.DB, actor.OrgID, in.GoalID, "goal", ""); err != nil {
				return err
			}
		}
		var number int64
		if err := s.deps.DB.QueryRow(ctx, `INSERT INTO work_org_counters (org_id, last_task_number) VALUES ($1, 1)
			ON CONFLICT (org_id) DO UPDATE SET last_task_number = work_org_counters.last_task_number + 1
			RETURNING last_task_number`, actor.OrgID).Scan(&number); err != nil {
			return fmt.Errorf("work: number the task: %w", err)
		}
		// Refused, the number is given back with the transaction.
		if !actor.Person() && number > MaxAgentTasks {
			return full(actor, fmt.Sprintf("The organization has %d tasks, the most agents may create up to", MaxAgentTasks),
				"", "ask a person to file it.")
		}
		position, err := s.lastPosition(ctx, actor.OrgID, lane.ID)
		if err != nil {
			return err
		}
		now := s.now()
		t := &store.WorkTask{
			ID: id, OrgID: actor.OrgID, Number: number, Title: title, Description: description, DoneWhen: doneWhen,
			LaneID: lane.ID, Position: position, Priority: string(priority), GoalID: nullable(in.GoalID), Source: string(SourceReliant),
			CreatedByKind: string(actor.Kind), CreatedByUserID: actor.UserID, CreatedByRunID: actor.RunID, CreatedByWorkflow: actor.WorkflowName,
			Version: 1, CreatedAt: now, UpdatedAt: now,
		}
		assign(t, assignee)
		if err := store.CreateWorkTask(ctx, s.deps.DB, t); err != nil {
			return fmt.Errorf("work: create task: %w", err)
		}
		if err := s.setTaskTags(ctx, actor.OrgID, id, tags); err != nil {
			return err
		}
		if err := s.addTaskProjects(ctx, actor.OrgID, id, projects); err != nil {
			return err
		}
		return s.record(ctx, actor, onTask(id), EventTaskCreated, TaskCreatedData{
			ViaChat: actor.ChatID != "", LaneID: lane.ID, LaneName: lane.Name, Category: Category(lane.Category),
		})
	})
	if err != nil {
		return Task{}, err
	}
	return s.task(ctx, actor, id)
}

func (s *service) setTaskTags(ctx context.Context, orgID, taskID string, tags []string) error {
	if err := s.requireTags(ctx, orgID, tags); err != nil {
		return err
	}
	if _, err := s.deps.DB.Exec(ctx, `DELETE FROM work_task_tags WHERE org_id = $1 AND task_id = $2`, orgID, taskID); err != nil {
		return fmt.Errorf("work: clear task tags: %w", err)
	}
	for _, t := range tags {
		if err := store.CreateWorkTaskTag(ctx, s.deps.DB, &store.WorkTaskTag{OrgID: orgID, TaskID: taskID, TagID: t}); err != nil {
			return fmt.Errorf("work: tag task: %w", err)
		}
	}
	return nil
}

func (s *service) addTaskProjects(ctx context.Context, orgID, taskID string, projects []string) error {
	for _, p := range projects {
		if err := store.CreateWorkTaskProject(ctx, s.deps.DB, &store.WorkTaskProject{OrgID: orgID, TaskID: taskID, ProjectID: p}); err != nil {
			return fmt.Errorf("work: add the task's project: %w", err)
		}
	}
	return nil
}

// task reads one task as the actor sees it.
func (s *service) task(ctx context.Context, actor Actor, id string) (Task, error) {
	r, err := row[store.WorkTask](ctx, s.deps.DB, actor.OrgID, id, "task", "")
	if err != nil {
		return Task{}, err
	}
	out, err := s.tasksFrom(ctx, actor, []*store.WorkTask{r})
	if err != nil {
		return Task{}, err
	}
	return out[0], nil
}

// GetTask implements Service.
func (s *service) GetTask(ctx context.Context, actor Actor, in GetTaskInput) (TaskDetail, error) {
	if err := s.admit(ctx, actor); err != nil {
		return TaskDetail{}, err
	}
	id := in.TaskID
	switch {
	case (id == "") == (in.Number == 0):
		return TaskDetail{}, invalid("ref", "a task id or a task number")
	case in.Number != 0:
		found, err := store.ListWorkTask(ctx, s.deps.DB, orm.WhereEq(store.WorkTaskFieldOrgID, actor.OrgID), orm.WhereEq(store.WorkTaskFieldNumber, in.Number))
		if err != nil {
			return TaskDetail{}, err
		}
		if len(found) == 0 {
			return TaskDetail{}, svcerr.NotFound("task")
		}
		id = found[0].ID
	}
	t, err := s.task(ctx, actor, id)
	if err != nil {
		return TaskDetail{}, err
	}
	out := TaskDetail{Task: t}
	if out.Links, err = s.links(ctx, actor, onTask(id)); err != nil {
		return TaskDetail{}, err
	}
	if out.Comments, out.CommentCount, err = s.newestComments(ctx, actor.OrgID, onTask(id)); err != nil {
		return TaskDetail{}, err
	}
	claims, err := rows[store.WorkClaim](ctx, s.deps.DB, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("org_id = ?", actor.OrgID).Where("task_id = ?", id).OrderExpr("fence DESC").Limit(DefaultPageSize)
	})
	if err != nil {
		return TaskDetail{}, err
	}
	out.Claims = s.claimsFrom(ctx, actor, claims)
	return out, nil
}

// filterTasks narrows q, over work_tasks, to the filter.
func (s *service) filterTasks(ctx context.Context, actor Actor, q *bun.SelectQuery, f TaskFilter) (*bun.SelectQuery, error) {
	org := actor.OrgID
	if len(f.LaneIDs) > 0 {
		ids, err := checkIDs("lane_ids", f.LaneIDs)
		if err != nil {
			return nil, err
		}
		q = q.Where("work_tasks.lane_id IN (?)", bun.List(ids))
	}
	if len(f.Categories) > 0 {
		for _, c := range f.Categories {
			if err := checkCategory(c); err != nil {
				return nil, err
			}
		}
		q = q.Where("EXISTS (SELECT 1 FROM work_lanes l WHERE l.org_id = work_tasks.org_id AND l.id = work_tasks.lane_id AND l.category IN (?))", bun.List(f.Categories))
	}
	if f.DirectGoalOnly && f.GoalID == "" {
		return nil, invalid("direct_goal_only", "needs goal_id")
	}
	if f.GoalID != "" {
		goals, err := s.goalTree(ctx, org)
		if err != nil {
			return nil, err
		}
		if _, ok := goals[f.GoalID]; !ok {
			return nil, svcerr.NotFound("goal")
		}
		ids := []string{f.GoalID}
		if !f.DirectGoalOnly {
			ids = goals.subtree(f.GoalID)
		}
		q = q.Where("work_tasks.goal_id IN (?)", bun.List(ids))
	}
	if f.TagID != "" {
		tags, err := s.tagSubtree(ctx, org, f.TagID)
		if err != nil {
			return nil, err
		}
		q = q.Where("EXISTS (SELECT 1 FROM work_task_tags x WHERE x.org_id = work_tasks.org_id AND x.task_id = work_tasks.id AND x.tag_id IN (?))", bun.List(tags))
	}
	if f.Assignee != nil && f.Assignee.Kind != "" {
		if !slices.Contains(AllAssigneeKinds, f.Assignee.Kind) {
			return nil, invalid("assignee.kind", "person or agent")
		}
		q = q.Where("work_tasks.assignee_kind = ?", string(f.Assignee.Kind))
		if f.Assignee.ID != "" {
			q = q.Where("work_tasks.assignee_id = ?", f.Assignee.ID)
		}
	}
	if f.Unassigned {
		q = q.Where("work_tasks.assignee_kind IS NULL")
	}
	if len(f.ProjectIDs) > 0 {
		ids, err := checkIDs("project_ids", f.ProjectIDs)
		if err != nil {
			return nil, err
		}
		// Which tasks concern a project is the project's to tell, so one the
		// actor may not read refuses the whole filter.
		if err := s.requireProjects(ctx, actor, ids); err != nil {
			return nil, err
		}
		q = q.Where("EXISTS (SELECT 1 FROM work_task_projects x WHERE x.org_id = work_tasks.org_id AND x.task_id = work_tasks.id AND x.project_id IN (?))", bun.List(ids))
	}
	const openWait = "EXISTS (SELECT 1 FROM work_waits w WHERE w.org_id = work_tasks.org_id AND w.task_id = work_tasks.id AND w.cleared_at IS NULL)"
	if f.Waiting != nil {
		if *f.Waiting {
			q = q.Where(openWait)
		} else {
			q = q.Where("NOT " + openWait)
		}
	}
	if f.WaitingOnUserID != "" {
		departed, err := s.departedWaitUsers(ctx, org)
		if err != nil {
			return nil, err
		}
		cond, args := asks("w", f.WaitingOnUserID, departed)
		q = q.Where("EXISTS (SELECT 1 FROM work_waits w WHERE w.org_id = work_tasks.org_id AND w.task_id = work_tasks.id AND w.cleared_at IS NULL AND "+cond+")", args...)
	}
	if f.Claimed != nil {
		const activeClaim = "EXISTS (SELECT 1 FROM work_claims c WHERE c.org_id = work_tasks.org_id AND c.task_id = work_tasks.id AND c.state = 'active' AND (c.lease_until IS NULL OR c.lease_until > ?))"
		if *f.Claimed {
			q = q.Where(activeClaim, s.now())
		} else {
			q = q.Where("NOT "+activeClaim, s.now())
		}
	}
	if f.CreatedByKind != "" {
		if !slices.Contains(AllAuthorKinds, f.CreatedByKind) {
			return nil, invalid("created_by_kind", "person or agent")
		}
		q = q.Where("work_tasks.created_by_kind = ?", string(f.CreatedByKind))
	}
	if search := strings.TrimSpace(f.Search); search != "" {
		if _, err := checkText("search", search, false, maxSearch); err != nil {
			return nil, err
		}
		q = q.Where("work_tasks.title ILIKE ?", "%"+orm.EscapeLike(search)+"%")
	}
	return q, nil
}

// ListTasks implements Service.
func (s *service) ListTasks(ctx context.Context, actor Actor, in ListTasksInput) (TaskPage, error) {
	if err := s.admit(ctx, actor); err != nil {
		return TaskPage{}, err
	}
	p, err := pageOf(in.Page)
	if err != nil {
		return TaskPage{}, err
	}
	var found []*store.WorkTask
	q := s.deps.DB.Bun().NewSelect().Model(&found).Where("work_tasks.org_id = ?", actor.OrgID)
	if q, err = s.filterTasks(ctx, actor, q, in.Filter); err != nil {
		return TaskPage{}, err
	}
	total, err := q.OrderExpr(taskOrder).Limit(p.limit).Offset(p.offset).ScanAndCount(ctx)
	if err != nil {
		return TaskPage{}, fmt.Errorf("work: list tasks: %w", err)
	}
	tasks, err := s.tasksFrom(ctx, actor, found)
	if err != nil {
		return TaskPage{}, err
	}
	return TaskPage{Tasks: tasks, PageResult: p.result(len(found), total)}, nil
}

// UpdateTask implements Service.
func (s *service) UpdateTask(ctx context.Context, actor Actor, in UpdateTaskInput) (Task, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Task{}, err
	}
	actor = s.named(ctx, actor)
	if in.ExpectedVersion <= 0 {
		return Task{}, invalid("expected_version", "the version you read")
	}
	text := func(field string, v *string, required bool, max int) (string, error) {
		if v == nil {
			return "", nil
		}
		return checkText(field, *v, required, max)
	}
	title, err := text("title", in.Title, true, maxTitle)
	if err != nil {
		return Task{}, err
	}
	description, err := text("description", in.Description, false, maxDescription)
	if err != nil {
		return Task{}, err
	}
	doneWhen, err := text("done_when", in.DoneWhen, false, maxDescription)
	if err != nil {
		return Task{}, err
	}
	var priority Priority
	if in.Priority != nil {
		if priority, err = checkPriority(*in.Priority); err != nil {
			return Task{}, err
		}
	}
	var assignee *Assignee
	if in.Assignee != nil {
		if assignee, err = s.checkAssignee(ctx, actor.OrgID, in.Assignee); err != nil {
			return Task{}, err
		}
	}
	var tags, projects []string
	if in.TagIDs != nil {
		if tags, err = checkIDs("tag_ids", *in.TagIDs); err != nil {
			return Task{}, err
		}
	}
	if in.ProjectIDs != nil {
		if projects, err = checkIDs("project_ids", *in.ProjectIDs); err != nil {
			return Task{}, err
		}
		if err := s.requireProjects(ctx, actor, projects); err != nil {
			return Task{}, err
		}
	}
	err = s.tx(ctx, func(ctx context.Context) error {
		t, err := s.lockTask(ctx, actor.OrgID, in.TaskID)
		if err != nil {
			return err
		}
		if t.Version != in.ExpectedVersion {
			return ErrStaleVersion
		}
		changed := TaskUpdatedData{Fields: []string{}}
		var columns []string
		set := func(field, column string, differs bool, apply func()) {
			if differs {
				apply()
				changed.Fields = append(changed.Fields, field)
				columns = append(columns, column)
			}
		}
		set("title", store.WorkTaskFieldTitle, in.Title != nil && title != t.Title, func() { t.Title = title })
		set("description", store.WorkTaskFieldDescription, in.Description != nil && description != t.Description, func() { t.Description = description })
		set("done_when", store.WorkTaskFieldDoneWhen, in.DoneWhen != nil && doneWhen != t.DoneWhen, func() { t.DoneWhen = doneWhen })
		set("priority", store.WorkTaskFieldPriority, in.Priority != nil && string(priority) != t.Priority, func() {
			t.Priority = string(priority)
			changed.Priority = priority
		})
		if in.GoalID != nil && *in.GoalID != deref(t.GoalID) {
			if *in.GoalID != "" {
				if _, err := row[store.WorkGoal](ctx, s.deps.DB, actor.OrgID, *in.GoalID, "goal", ""); err != nil {
					return err
				}
			}
			set("goal_id", store.WorkTaskFieldGoalID, true, func() { t.GoalID = nullable(*in.GoalID) })
		}
		if in.TagIDs != nil {
			had, err := s.taskTagIDs(ctx, actor.OrgID, t.ID)
			if err != nil {
				return err
			}
			if !sameSet(had, tags) {
				if err := s.setTaskTags(ctx, actor.OrgID, t.ID, tags); err != nil {
					return err
				}
				changed.Fields = append(changed.Fields, "tag_ids")
			}
		}
		if in.ProjectIDs != nil {
			differs, err := s.replaceTaskProjects(ctx, actor, t.ID, projects)
			if err != nil {
				return err
			}
			if differs {
				changed.Fields = append(changed.Fields, "project_ids")
			}
		}
		reassigned := false
		if in.Assignee != nil {
			before := assignedData(t)
			assign(t, assignee)
			if reassigned = before != assignedData(t); reassigned {
				columns = append(columns, store.WorkTaskFieldAssigneeKind, store.WorkTaskFieldAssigneeID)
			}
		}
		if len(changed.Fields) == 0 && !reassigned {
			return nil
		}
		t.Version++
		if err := store.UpdateWorkTaskMasked(ctx, s.deps.DB, t, append(columns, store.WorkTaskFieldVersion)); err != nil {
			return fmt.Errorf("work: update task: %w", err)
		}
		if len(changed.Fields) > 0 {
			if err := s.record(ctx, actor, onTask(t.ID), EventTaskUpdated, changed); err != nil {
				return err
			}
		}
		if reassigned {
			return s.record(ctx, actor, onTask(t.ID), EventTaskAssigned, assignedData(t))
		}
		return nil
	})
	if err != nil {
		return Task{}, err
	}
	return s.task(ctx, actor, in.TaskID)
}

func (s *service) taskTagIDs(ctx context.Context, orgID, taskID string) ([]string, error) {
	got, err := store.ListWorkTaskTag(ctx, s.deps.DB, orm.WhereEq(store.WorkTaskTagFieldOrgID, orgID), orm.WhereEq(store.WorkTaskTagFieldTaskID, taskID))
	if err != nil {
		return nil, err
	}
	out := make([]string, len(got))
	for i, g := range got {
		out[i] = g.TagID
	}
	return out, nil
}

// replaceTaskProjects makes want the task's projects among those the actor
// may read; the others stay.
func (s *service) replaceTaskProjects(ctx context.Context, actor Actor, taskID string, want []string) (bool, error) {
	got, err := store.ListWorkTaskProject(ctx, s.deps.DB,
		orm.WhereEq(store.WorkTaskProjectFieldOrgID, actor.OrgID), orm.WhereEq(store.WorkTaskProjectFieldTaskID, taskID))
	if err != nil {
		return false, err
	}
	have := make([]string, len(got))
	for i, g := range got {
		have[i] = g.ProjectID
	}
	readable, err := s.readableProjects(ctx, actor, have)
	if err != nil {
		return false, err
	}
	differs := false
	for _, id := range have {
		if readable[id] && !slices.Contains(want, id) {
			if err := store.DeleteWorkTaskProjectByPK(ctx, s.deps.DB, actor.OrgID, taskID, id); err != nil {
				return false, fmt.Errorf("work: remove the task's project: %w", err)
			}
			differs = true
		}
	}
	var add []string
	for _, id := range want {
		if !slices.Contains(have, id) {
			add = append(add, id)
		}
	}
	return differs || len(add) > 0, s.addTaskProjects(ctx, actor.OrgID, taskID, add)
}

// MoveTask implements Service.
func (s *service) MoveTask(ctx context.Context, actor Actor, in MoveTaskInput) (Task, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Task{}, err
	}
	actor = s.named(ctx, actor)
	switch {
	case in.ExpectedVersion <= 0:
		return Task{}, invalid("expected_version", "the version you read")
	case in.BeforeTaskID != "" && in.AfterTaskID != "":
		return Task{}, invalid("after_task_id", "before a task or after one, not both")
	case in.TaskID != "" && (in.BeforeTaskID == in.TaskID || in.AfterTaskID == in.TaskID):
		return Task{}, invalid("before_task_id", "another task")
	}
	if err := s.lapseExpired(ctx, actor.OrgID); err != nil {
		return Task{}, err
	}
	err := s.taskClaimTx(ctx, func(ctx context.Context) (*store.WorkTask, error) {
		if err := s.lockBoard(ctx, actor.OrgID); err != nil {
			return nil, err
		}
		return s.lockTask(ctx, actor.OrgID, in.TaskID)
	}, func(ctx context.Context, t *store.WorkTask) error {
		if err := s.checkFence(ctx, actor, t, in.Fence); err != nil {
			return err
		}
		if t.Version != in.ExpectedVersion {
			return ErrStaleVersion
		}
		lanes, err := s.lanesByID(ctx, actor.OrgID)
		if err != nil {
			return err
		}
		from, to := lanes[t.LaneID], lanes[in.LaneID]
		if to == nil {
			return svcerr.NotFound("lane")
		}
		if from == nil {
			return errors.New("work: the task's lane is gone")
		}
		if !actor.Person() && !actor.MayAccept && Category(from.Category) == CategoryTriage && Category(to.Category) != CategoryTriage {
			return ErrTriage
		}
		position, err := s.placeAt(ctx, t, to.ID, in.BeforeTaskID, in.AfterTaskID)
		if err != nil {
			return err
		}
		t.LaneID, t.Position = to.ID, position
		t.Version++
		if err := store.UpdateWorkTaskMasked(ctx, s.deps.DB, t, []string{store.WorkTaskFieldLaneID, store.WorkTaskFieldPosition, store.WorkTaskFieldVersion}); err != nil {
			return fmt.Errorf("work: move task: %w", err)
		}
		if from.ID == to.ID {
			return nil
		}
		if err := s.record(ctx, actor, onTask(t.ID), EventTaskLaneChanged, laneChange(from, to)); err != nil {
			return err
		}
		if finished(Category(to.Category)) {
			return s.settleTaskWaits(ctx, actor.OrgID, []*store.WorkTask{t})
		}
		return nil
	})
	if err != nil {
		return Task{}, err
	}
	return s.task(ctx, actor, in.TaskID)
}

// placeAt is the position that puts t before or after another task of the
// lane, else last. Order is by priority first, so this places it among its
// equals.
func (s *service) placeAt(ctx context.Context, t *store.WorkTask, laneID, before, after string) (float64, error) {
	beside := before + after
	if beside == "" {
		if laneID == t.LaneID {
			return t.Position, nil
		}
		return s.lastPosition(ctx, t.OrgID, laneID)
	}
	for attempt := 0; ; attempt++ {
		other, err := row[store.WorkTask](ctx, s.deps.DB, t.OrgID, beside, "task", "")
		if err != nil {
			return 0, err
		}
		if other.LaneID != laneID {
			return 0, invalid("before_task_id", "a task of the lane moved to")
		}
		// The neighbour on the far side of the gap.
		query := `SELECT max(position) FROM work_tasks WHERE org_id = $1 AND lane_id = $2 AND position < $3 AND id <> $4`
		edge := -positionStep
		if after != "" {
			query = `SELECT min(position) FROM work_tasks WHERE org_id = $1 AND lane_id = $2 AND position > $3 AND id <> $4`
			edge = positionStep
		}
		var neighbour *float64
		if err := s.deps.DB.QueryRow(ctx, query, t.OrgID, laneID, other.Position, t.ID).Scan(&neighbour); err != nil {
			return 0, fmt.Errorf("work: find the neighbour: %w", err)
		}
		if neighbour == nil {
			return other.Position + float64(edge), nil
		}
		mid := (*neighbour + other.Position) / 2
		if mid != *neighbour && mid != other.Position {
			return mid, nil
		}
		if attempt > 0 {
			return 0, errors.New("work: no room left in the lane")
		}
		if _, err := s.deps.DB.Exec(ctx, `UPDATE work_tasks SET position = r.n * $3
			FROM (SELECT id, row_number() OVER (ORDER BY position, number) AS n FROM work_tasks WHERE org_id = $1 AND lane_id = $2) r
			WHERE work_tasks.org_id = $1 AND work_tasks.id = r.id`, t.OrgID, laneID, float64(positionStep)); err != nil {
			return 0, fmt.Errorf("work: renumber the lane: %w", err)
		}
	}
}
