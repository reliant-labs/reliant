// Copyright (c) 2026 Reliant Labs

package work

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/store"
)

// tree is a parent-pointer forest: goals or tags, id to parent ("" at a
// root).
type tree map[string]string

// depth is how many nodes from id up to its root, id included.
func (t tree) depth(id string) int {
	n := 0
	for ; id != "" && n <= len(t); id = t[id] {
		n++
	}
	return n
}

// height is how many nodes the deepest chain under id has, id included.
func (t tree) height(id string) int {
	h, top := 1, t.depth(id)
	for _, node := range t.subtree(id) {
		h = max(h, t.depth(node)-top+1)
	}
	return h
}

// subtree is id and every descendant.
func (t tree) subtree(id string) []string {
	children := make(map[string][]string, len(t))
	for c, p := range t {
		children[p] = append(children[p], c)
	}
	out := []string{id}
	for i := 0; i < len(out); i++ {
		out = append(out, children[out[i]]...)
	}
	return out
}

// rollUp is each node's own counts plus those of every node under it.
func (t tree) rollUp(own map[string][2]int32) map[string][2]int32 {
	out := make(map[string][2]int32, len(t))
	for id, counts := range own {
		for at, n := id, 0; at != "" && n <= len(t); at, n = t[at], n+1 {
			sum := out[at]
			out[at] = [2]int32{sum[0] + counts[0], sum[1] + counts[1]}
		}
	}
	return out
}

// reparent checks that id may sit under parent: no cycle, and nothing past
// MaxDepth. id may be new (not yet in the tree).
func (t tree) reparent(id, parent, what string) error {
	if parent == "" {
		return nil
	}
	if _, ok := t[parent]; !ok {
		return svcerr.NotFound("parent " + what)
	}
	for at, n := parent, 0; at != "" && n <= len(t); at, n = t[at], n+1 {
		if at == id {
			return refuse(ErrCycle, "a "+what+" cannot sit under itself or its own descendant")
		}
	}
	height := 1
	if _, ok := t[id]; ok {
		height = t.height(id)
	}
	if t.depth(parent)+height > MaxDepth {
		return refuse(ErrTooDeep, fmt.Sprintf("%ss nest at most %d deep", what, MaxDepth))
	}
	return nil
}

func (s *service) goalTree(ctx context.Context, orgID string) (tree, error) {
	// The shape alone: a goal's text is large and no part of the tree.
	all, err := rows[store.WorkGoal](ctx, s.deps.DB, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Column("id", "parent_goal_id").Where("org_id = ?", orgID)
	})
	if err != nil {
		return nil, err
	}
	out := tree{}
	for _, g := range all {
		out[g.ID] = deref(g.ParentGoalID)
	}
	return out, nil
}

// goalProgress counts each goal's own tasks by whether they are done; dropped
// ones are counted in neither.
func (s *service) goalProgress(ctx context.Context, orgID string) (map[string][2]int32, error) {
	var counted []struct {
		GoalID string `bun:"goal_id"`
		Done   int32  `bun:"done"`
		Total  int32  `bun:"total"`
	}
	err := s.deps.DB.Bun().NewRaw(`SELECT t.goal_id, count(*) FILTER (WHERE l.category = 'done') AS done, count(*) AS total
		FROM work_tasks t JOIN work_lanes l ON l.org_id = t.org_id AND l.id = t.lane_id
		WHERE t.org_id = ? AND t.goal_id IS NOT NULL AND l.category <> 'dropped'
		GROUP BY t.goal_id`, orgID).Scan(ctx, &counted)
	if err != nil {
		return nil, fmt.Errorf("work: count goal progress: %w", err)
	}
	out := map[string][2]int32{}
	for _, c := range counted {
		out[c.GoalID] = [2]int32{c.Done, c.Total}
	}
	return out, nil
}

// goalsFrom is rows as Goals, with their tags and progress.
func (s *service) goalsFrom(ctx context.Context, orgID string, in []*store.WorkGoal) ([]Goal, error) {
	out := make([]Goal, 0, len(in))
	if len(in) == 0 {
		return out, nil
	}
	ids := make([]string, len(in))
	for i, g := range in {
		ids[i] = g.ID
	}
	tagged, err := rows[store.WorkGoalTag](ctx, s.deps.DB, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("org_id = ?", orgID).Where("goal_id IN (?)", bun.List(ids)).OrderExpr("goal_id, tag_id")
	})
	if err != nil {
		return nil, err
	}
	tags := map[string][]string{}
	for _, t := range tagged {
		tags[t.GoalID] = append(tags[t.GoalID], t.TagID)
	}
	goals, err := s.goalTree(ctx, orgID)
	if err != nil {
		return nil, err
	}
	progress, err := s.goalProgress(ctx, orgID)
	if err != nil {
		return nil, err
	}
	totals := goals.rollUp(progress)
	for _, r := range in {
		g := Goal{
			ID: r.ID, Title: r.Title, Description: r.Description, DoneWhen: r.DoneWhen, OwnerUserID: deref(r.OwnerUserID),
			ParentGoalID: deref(r.ParentGoalID), ClosedAt: r.ClosedAt, Version: r.Version, TagIDs: tags[r.ID],
			CreatedBy: Author{Kind: ActorKind(r.CreatedByKind), UserID: r.CreatedByUserID, WorkflowName: r.CreatedByWorkflow},
			CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		}
		if r.DueOn != nil {
			g.DueOn = r.DueOn.Format(time.DateOnly)
		}
		g.TasksDone, g.TasksTotal = totals[r.ID][0], totals[r.ID][1]
		out = append(out, g)
	}
	return out, nil
}

func (s *service) goal(ctx context.Context, orgID, id string) (Goal, error) {
	r, err := row[store.WorkGoal](ctx, s.deps.DB, orgID, id, "goal", "")
	if err != nil {
		return Goal{}, err
	}
	out, err := s.goalsFrom(ctx, orgID, []*store.WorkGoal{r})
	if err != nil {
		return Goal{}, err
	}
	return out[0], nil
}

// ListGoals implements Service.
func (s *service) ListGoals(ctx context.Context, actor Actor, in ListGoalsInput) (GoalPage, error) {
	if err := s.admit(ctx, actor); err != nil {
		return GoalPage{}, err
	}
	p, err := pageOf(in.Page)
	if err != nil {
		return GoalPage{}, err
	}
	var found []*store.WorkGoal
	q := s.deps.DB.Bun().NewSelect().Model(&found).Where("work_goals.org_id = ?", actor.OrgID)
	if !in.IncludeClosed {
		q = q.Where("work_goals.closed_at IS NULL")
	}
	if in.TagID != "" {
		tags, err := s.tagSubtree(ctx, actor.OrgID, in.TagID)
		if err != nil {
			return GoalPage{}, err
		}
		q = q.Where("EXISTS (SELECT 1 FROM work_goal_tags x WHERE x.org_id = work_goals.org_id AND x.goal_id = work_goals.id AND x.tag_id IN (?))", bun.List(tags))
	}
	total, err := q.OrderExpr("work_goals.created_at ASC, work_goals.id ASC").Limit(p.limit).Offset(p.offset).ScanAndCount(ctx)
	if err != nil {
		return GoalPage{}, fmt.Errorf("work: list goals: %w", err)
	}
	goals, err := s.goalsFrom(ctx, actor.OrgID, found)
	if err != nil {
		return GoalPage{}, err
	}
	return GoalPage{Goals: goals, PageResult: p.result(len(found), total)}, nil
}

// GetGoal implements Service.
func (s *service) GetGoal(ctx context.Context, actor Actor, goalID string) (GoalDetail, error) {
	if err := s.admit(ctx, actor); err != nil {
		return GoalDetail{}, err
	}
	g, err := s.goal(ctx, actor.OrgID, goalID)
	if err != nil {
		return GoalDetail{}, err
	}
	links, err := s.links(ctx, actor, onGoal(goalID))
	if err != nil {
		return GoalDetail{}, err
	}
	comments, count, err := s.newestComments(ctx, actor.OrgID, onGoal(goalID))
	if err != nil {
		return GoalDetail{}, err
	}
	return GoalDetail{Goal: g, Links: links, Comments: comments, CommentCount: count}, nil
}

func checkDueOn(v string) (*time.Time, error) {
	if v == "" {
		return nil, nil
	}
	d, err := time.Parse(time.DateOnly, v)
	if err != nil || d.Year() < 1970 || d.Year() > 9999 {
		return nil, invalid("due_on", "a date as YYYY-MM-DD")
	}
	return &d, nil
}

// CreateGoal implements Service.
func (s *service) CreateGoal(ctx context.Context, actor Actor, in CreateGoalInput) (Goal, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Goal{}, err
	}
	actor = s.named(ctx, actor)
	title, err := checkText("title", in.Title, true, maxTitle)
	if err != nil {
		return Goal{}, err
	}
	description, err := checkText("description", in.Description, false, maxDescription)
	if err != nil {
		return Goal{}, err
	}
	doneWhen, err := checkText("done_when", in.DoneWhen, false, maxDescription)
	if err != nil {
		return Goal{}, err
	}
	due, err := checkDueOn(in.DueOn)
	if err != nil {
		return Goal{}, err
	}
	tags, err := checkIDs("tag_ids", in.TagIDs)
	if err != nil {
		return Goal{}, err
	}
	if in.OwnerUserID != "" {
		if err := s.requireMember(ctx, "owner_user_id", in.OwnerUserID, actor.OrgID); err != nil {
			return Goal{}, err
		}
	}
	id := newID()
	var out Goal
	err = s.tx(ctx, func(ctx context.Context) error {
		if err := s.lockBoard(ctx, actor.OrgID); err != nil {
			return err
		}
		if err := s.roomForGoal(ctx, actor); err != nil {
			return err
		}
		goals, err := s.goalTree(ctx, actor.OrgID)
		if err != nil {
			return err
		}
		if err := goals.reparent(id, in.ParentGoalID, "goal"); err != nil {
			return err
		}
		now := s.now()
		if err := store.CreateWorkGoal(ctx, s.deps.DB, &store.WorkGoal{
			ID: id, OrgID: actor.OrgID, Title: title, Description: description, DoneWhen: doneWhen,
			OwnerUserID: nullable(in.OwnerUserID), DueOn: due, ParentGoalID: nullable(in.ParentGoalID), Version: 1,
			CreatedByKind: string(actor.Kind), CreatedByUserID: actor.UserID, CreatedByRunID: actor.RunID, CreatedByWorkflow: actor.WorkflowName,
			CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return fmt.Errorf("work: create goal: %w", err)
		}
		if err := s.setGoalTags(ctx, actor.OrgID, id, tags); err != nil {
			return err
		}
		if err := s.record(ctx, actor, onGoal(id), EventGoalCreated, GoalCreatedData{ParentGoalID: in.ParentGoalID}); err != nil {
			return err
		}
		out, err = s.goal(ctx, actor.OrgID, id)
		return err
	})
	return out, err
}

// UpdateGoal implements Service.
func (s *service) UpdateGoal(ctx context.Context, actor Actor, in UpdateGoalInput) (Goal, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Goal{}, err
	}
	actor = s.named(ctx, actor)
	if in.Closed != nil {
		if err := personOnly(actor, "close or reopen a goal"); err != nil {
			return Goal{}, err
		}
	}
	if in.ExpectedVersion <= 0 {
		return Goal{}, invalid("expected_version", "the version you read")
	}
	text := func(field string, v *string, required bool, max int) (string, error) {
		if v == nil {
			return "", nil
		}
		return checkText(field, *v, required, max)
	}
	title, err := text("title", in.Title, true, maxTitle)
	if err != nil {
		return Goal{}, err
	}
	description, err := text("description", in.Description, false, maxDescription)
	if err != nil {
		return Goal{}, err
	}
	doneWhen, err := text("done_when", in.DoneWhen, false, maxDescription)
	if err != nil {
		return Goal{}, err
	}
	var due *time.Time
	if in.DueOn != nil {
		if due, err = checkDueOn(*in.DueOn); err != nil {
			return Goal{}, err
		}
	}
	var tags []string
	if in.TagIDs != nil {
		if tags, err = checkIDs("tag_ids", *in.TagIDs); err != nil {
			return Goal{}, err
		}
	}
	if in.OwnerUserID != nil && *in.OwnerUserID != "" {
		if err := s.requireMember(ctx, "owner_user_id", *in.OwnerUserID, actor.OrgID); err != nil {
			return Goal{}, err
		}
	}
	var out Goal
	err = s.tx(ctx, func(ctx context.Context) error {
		if err := s.lockBoard(ctx, actor.OrgID); err != nil {
			return err
		}
		r, err := row[store.WorkGoal](ctx, s.deps.DB, actor.OrgID, in.GoalID, "goal", "NO KEY UPDATE")
		if err != nil {
			return err
		}
		if r.Version != in.ExpectedVersion {
			return ErrStaleVersion
		}
		changed := GoalUpdatedData{Fields: []string{}}
		var columns []string
		set := func(field, column string, differs bool, apply func()) {
			if differs {
				apply()
				changed.Fields = append(changed.Fields, field)
				columns = append(columns, column)
			}
		}
		set("title", store.WorkGoalFieldTitle, in.Title != nil && title != r.Title, func() { r.Title = title })
		set("description", store.WorkGoalFieldDescription, in.Description != nil && description != r.Description, func() { r.Description = description })
		set("done_when", store.WorkGoalFieldDoneWhen, in.DoneWhen != nil && doneWhen != r.DoneWhen, func() { r.DoneWhen = doneWhen })
		if in.OwnerUserID != nil {
			set("owner_user_id", store.WorkGoalFieldOwnerUserID, *in.OwnerUserID != deref(r.OwnerUserID), func() { r.OwnerUserID = nullable(*in.OwnerUserID) })
		}
		if in.DueOn != nil {
			had := ""
			if r.DueOn != nil {
				had = r.DueOn.Format(time.DateOnly)
			}
			set("due_on", store.WorkGoalFieldDueOn, had != *in.DueOn, func() { r.DueOn = due })
		}
		if in.ParentGoalID != nil && *in.ParentGoalID != deref(r.ParentGoalID) {
			goals, err := s.goalTree(ctx, actor.OrgID)
			if err != nil {
				return err
			}
			if err := goals.reparent(r.ID, *in.ParentGoalID, "goal"); err != nil {
				return err
			}
			set("parent_goal_id", store.WorkGoalFieldParentGoalID, true, func() { r.ParentGoalID = nullable(*in.ParentGoalID) })
		}
		if in.Closed != nil {
			if !*in.Closed && r.ClosedAt != nil {
				if err := s.roomForGoal(ctx, actor); err != nil {
					return err
				}
			}
			set("closed", store.WorkGoalFieldClosedAt, *in.Closed != (r.ClosedAt != nil), func() {
				r.ClosedAt = nil
				if *in.Closed {
					now := s.now()
					r.ClosedAt = &now
				}
				changed.Closed = in.Closed
			})
		}
		if in.TagIDs != nil {
			had, err := s.goalTagIDs(ctx, actor.OrgID, r.ID)
			if err != nil {
				return err
			}
			if !sameSet(had, tags) {
				if err := s.setGoalTags(ctx, actor.OrgID, r.ID, tags); err != nil {
					return err
				}
				changed.Fields = append(changed.Fields, "tag_ids")
			}
		}
		if len(changed.Fields) > 0 {
			r.Version++
			if err := store.UpdateWorkGoalMasked(ctx, s.deps.DB, r, append(columns, store.WorkGoalFieldVersion)); err != nil {
				return fmt.Errorf("work: update goal: %w", err)
			}
			if err := s.record(ctx, actor, onGoal(r.ID), EventGoalUpdated, changed); err != nil {
				return err
			}
		}
		out, err = s.goal(ctx, actor.OrgID, r.ID)
		return err
	})
	return out, err
}

func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

func (s *service) goalTagIDs(ctx context.Context, orgID, goalID string) ([]string, error) {
	got, err := store.ListWorkGoalTag(ctx, s.deps.DB, orm.WhereEq(store.WorkGoalTagFieldOrgID, orgID), orm.WhereEq(store.WorkGoalTagFieldGoalID, goalID))
	if err != nil {
		return nil, err
	}
	out := make([]string, len(got))
	for i, g := range got {
		out[i] = g.TagID
	}
	return out, nil
}

func (s *service) setGoalTags(ctx context.Context, orgID, goalID string, tags []string) error {
	if err := s.requireTags(ctx, orgID, tags); err != nil {
		return err
	}
	if _, err := s.deps.DB.Exec(ctx, `DELETE FROM work_goal_tags WHERE org_id = $1 AND goal_id = $2`, orgID, goalID); err != nil {
		return fmt.Errorf("work: clear goal tags: %w", err)
	}
	for _, t := range tags {
		if err := store.CreateWorkGoalTag(ctx, s.deps.DB, &store.WorkGoalTag{OrgID: orgID, GoalID: goalID, TagID: t}); err != nil {
			return fmt.Errorf("work: tag goal: %w", err)
		}
	}
	return nil
}
