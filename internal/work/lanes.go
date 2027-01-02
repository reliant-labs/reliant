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

// defaultLanes is what an org's board starts with.
var defaultLanes = []struct {
	name     string
	category Category
}{
	{"Triage", CategoryTriage},
	{"Ready", CategoryReady},
	{"Building", CategoryInProgress},
	{"Review", CategoryReview},
	{"Shipping", CategoryShipping},
	{"Done", CategoryDone},
	{"Dropped", CategoryDropped},
}

// requiredCategories always have at least one lane.
var requiredCategories = []Category{CategoryTriage, CategoryReady, CategoryDone, CategoryDropped}

func (s *service) lanes(ctx context.Context, orgID string) ([]*store.WorkLane, error) {
	return rows[store.WorkLane](ctx, s.deps.DB, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("org_id = ?", orgID).OrderExpr("position ASC, created_at ASC, id ASC")
	})
}

// seedLanes gives an org its default board on first use. Called before the
// write's own transaction: it takes the board lock exclusively.
func (s *service) seedLanes(ctx context.Context, orgID string) error {
	has := func(ctx context.Context) (bool, error) {
		n, err := store.CountWorkLane(ctx, s.deps.DB, orm.WhereEq(store.WorkLaneFieldOrgID, orgID))
		return n > 0, err
	}
	if ok, err := has(ctx); err != nil || ok {
		return err
	}
	return s.tx(ctx, func(ctx context.Context) error {
		if err := s.lockBoard(ctx, orgID); err != nil {
			return err
		}
		if ok, err := has(ctx); err != nil || ok {
			return err
		}
		now := s.now()
		for i, l := range defaultLanes {
			if err := store.CreateWorkLane(ctx, s.deps.DB, &store.WorkLane{
				ID: newID(), OrgID: orgID, Name: l.name, Category: string(l.category), Position: int32(i),
				CreatedAt: now, UpdatedAt: now,
			}); err != nil {
				return fmt.Errorf("work: seed lanes: %w", err)
			}
		}
		return nil
	})
}

func laneFrom(r *store.WorkLane) Lane {
	return Lane{ID: r.ID, Name: r.Name, Category: Category(r.Category), Position: r.Position}
}

func lanesFrom(in []*store.WorkLane) []Lane {
	out := make([]Lane, len(in))
	for i, r := range in {
		out[i] = laneFrom(r)
	}
	return out
}

// lanesByID is the org's lanes by id.
func (s *service) lanesByID(ctx context.Context, orgID string) (map[string]*store.WorkLane, error) {
	all, err := s.lanes(ctx, orgID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*store.WorkLane, len(all))
	for _, l := range all {
		out[l.ID] = l
	}
	return out, nil
}

// firstLane is the first lane of a category.
func firstLane(lanes []*store.WorkLane, c Category) (*store.WorkLane, error) {
	for _, l := range lanes {
		if Category(l.Category) == c {
			return l, nil
		}
	}
	return nil, svcerr.FailedPrecondition(fmt.Sprintf("the board has no %s lane", c))
}

// ListLanes implements Service.
func (s *service) ListLanes(ctx context.Context, actor Actor) ([]Lane, error) {
	if err := s.admit(ctx, actor); err != nil {
		return nil, err
	}
	if err := s.seedLanes(ctx, actor.OrgID); err != nil {
		return nil, err
	}
	all, err := s.lanes(ctx, actor.OrgID)
	if err != nil {
		return nil, err
	}
	return lanesFrom(all), nil
}

// manageBoard is the start of every lane change: a person, on a seeded board.
func (s *service) manageBoard(ctx context.Context, actor Actor) error {
	if err := s.admit(ctx, actor); err != nil {
		return err
	}
	if err := personOnly(actor, "change the board's lanes"); err != nil {
		return err
	}
	return s.seedLanes(ctx, actor.OrgID)
}

func checkCategory(c Category) error {
	if !slices.Contains(AllCategories, c) {
		return invalid("category", "not a lane category")
	}
	return nil
}

func laneWriteErr(err error) error {
	if orm.IsUniqueViolation(err) {
		return refuse(ErrDuplicate, "a lane with that name exists")
	}
	return err
}

// CreateLane implements Service.
func (s *service) CreateLane(ctx context.Context, actor Actor, in CreateLaneInput) (Lane, error) {
	if err := s.manageBoard(ctx, actor); err != nil {
		return Lane{}, err
	}
	name, err := checkText("name", in.Name, true, maxName)
	if err != nil {
		return Lane{}, err
	}
	if err := checkCategory(in.Category); err != nil {
		return Lane{}, err
	}
	var out Lane
	err = s.tx(ctx, func(ctx context.Context) error {
		if err := s.lockBoard(ctx, actor.OrgID); err != nil {
			return err
		}
		all, err := s.lanes(ctx, actor.OrgID)
		if err != nil {
			return err
		}
		if len(all) >= MaxLanes {
			return full(actor, fmt.Sprintf("The board has %d lanes, the most it may hold", MaxLanes), "Delete one to add another.", "ask a person.")
		}
		position := int32(0)
		if len(all) > 0 {
			position = all[len(all)-1].Position + 1
		}
		now := s.now()
		r := &store.WorkLane{ID: newID(), OrgID: actor.OrgID, Name: name, Category: string(in.Category), Position: position, CreatedAt: now, UpdatedAt: now}
		if err := store.CreateWorkLane(ctx, s.deps.DB, r); err != nil {
			return laneWriteErr(err)
		}
		out = laneFrom(r)
		return s.record(ctx, actor, subject{}, EventLaneCreated, LaneData{LaneID: r.ID, Name: r.Name, Category: in.Category})
	})
	return out, err
}

// keepsRequired refuses a change that takes away the last lane of a required
// category.
func keepsRequired(all []*store.WorkLane, leaving *store.WorkLane) error {
	c := Category(leaving.Category)
	if !slices.Contains(requiredCategories, c) {
		return nil
	}
	for _, l := range all {
		if l.ID != leaving.ID && Category(l.Category) == c {
			return nil
		}
	}
	return refuse(ErrLaneRequired, fmt.Sprintf("this is the only %s lane, and every board needs one", c))
}

func findLane(all []*store.WorkLane, id string) (*store.WorkLane, error) {
	for _, l := range all {
		if l.ID == id {
			return l, nil
		}
	}
	return nil, svcerr.NotFound("lane")
}

// UpdateLane implements Service.
func (s *service) UpdateLane(ctx context.Context, actor Actor, in UpdateLaneInput) (Lane, error) {
	if err := s.manageBoard(ctx, actor); err != nil {
		return Lane{}, err
	}
	var name string
	if in.Name != nil {
		var err error
		if name, err = checkText("name", *in.Name, true, maxName); err != nil {
			return Lane{}, err
		}
	}
	if in.Category != nil {
		if err := checkCategory(*in.Category); err != nil {
			return Lane{}, err
		}
	}
	var out Lane
	err := s.tx(ctx, func(ctx context.Context) error {
		if err := s.lockBoard(ctx, actor.OrgID); err != nil {
			return err
		}
		all, err := s.lanes(ctx, actor.OrgID)
		if err != nil {
			return err
		}
		r, err := findLane(all, in.LaneID)
		if err != nil {
			return err
		}
		recategorized := in.Category != nil && Category(r.Category) != *in.Category
		if recategorized {
			if err := keepsRequired(all, r); err != nil {
				return err
			}
			r.Category = string(*in.Category)
		}
		if in.Name != nil {
			r.Name = name
		}
		if err := store.UpdateWorkLaneMasked(ctx, s.deps.DB, r, []string{store.WorkLaneFieldName, store.WorkLaneFieldCategory}); err != nil {
			return laneWriteErr(err)
		}
		out = laneFrom(r)
		if recategorized && finished(Category(r.Category)) {
			tasks, err := s.tasksInLane(ctx, actor.OrgID, r.ID)
			if err != nil {
				return err
			}
			if err := s.settleTaskWaits(ctx, actor.OrgID, tasks); err != nil {
				return err
			}
		}
		return s.record(ctx, actor, subject{}, EventLaneUpdated, LaneData{LaneID: r.ID, Name: r.Name, Category: Category(r.Category)})
	})
	return out, err
}

// ReorderLanes implements Service.
func (s *service) ReorderLanes(ctx context.Context, actor Actor, laneIDs []string) ([]Lane, error) {
	if err := s.manageBoard(ctx, actor); err != nil {
		return nil, err
	}
	var out []Lane
	err := s.tx(ctx, func(ctx context.Context) error {
		if err := s.lockBoard(ctx, actor.OrgID); err != nil {
			return err
		}
		all, err := s.lanes(ctx, actor.OrgID)
		if err != nil {
			return err
		}
		left := map[string]*store.WorkLane{}
		for _, l := range all {
			left[l.ID] = l
		}
		out = make([]Lane, 0, len(all))
		for i, id := range laneIDs {
			l, ok := left[id]
			if !ok {
				return invalid("lane_ids", "every lane of the board, once")
			}
			delete(left, id)
			l.Position = int32(i)
			if err := store.UpdateWorkLaneMasked(ctx, s.deps.DB, l, []string{store.WorkLaneFieldPosition}); err != nil {
				return err
			}
			out = append(out, laneFrom(l))
		}
		if len(left) > 0 {
			return invalid("lane_ids", "every lane of the board, once")
		}
		return s.record(ctx, actor, subject{}, EventLaneReordered, LaneReorderedData{LaneIDs: laneIDs})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *service) tasksInLane(ctx context.Context, orgID, laneID string) ([]*store.WorkTask, error) {
	return rows[store.WorkTask](ctx, s.deps.DB, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("org_id = ?", orgID).Where("lane_id = ?", laneID).OrderExpr("number ASC")
	})
}

// DeleteLane implements Service.
func (s *service) DeleteLane(ctx context.Context, actor Actor, in DeleteLaneInput) error {
	if err := s.manageBoard(ctx, actor); err != nil {
		return err
	}
	if in.MoveToLaneID == in.LaneID && in.LaneID != "" {
		return invalid("move_to_lane_id", "a different lane")
	}
	return s.tx(ctx, func(ctx context.Context) error {
		if err := s.lockBoard(ctx, actor.OrgID); err != nil {
			return err
		}
		all, err := s.lanes(ctx, actor.OrgID)
		if err != nil {
			return err
		}
		gone, err := findLane(all, in.LaneID)
		if err != nil {
			return err
		}
		if err := keepsRequired(all, gone); err != nil {
			return err
		}
		var to *store.WorkLane
		if in.MoveToLaneID != "" {
			if to, err = findLane(all, in.MoveToLaneID); err != nil {
				return err
			}
		}
		tasks, err := s.tasksInLane(ctx, actor.OrgID, gone.ID)
		if err != nil {
			return err
		}
		if len(tasks) > 0 {
			if to == nil {
				return ErrLaneHasTasks
			}
			if _, err := s.deps.DB.Exec(ctx, `UPDATE work_tasks SET lane_id = $1, version = version + 1, updated_at = $2
				WHERE org_id = $3 AND lane_id = $4`, to.ID, s.now(), actor.OrgID, gone.ID); err != nil {
				return fmt.Errorf("work: move the lane's tasks: %w", err)
			}
			for _, t := range tasks {
				if err := s.record(ctx, actor, onTask(t.ID), EventTaskLaneChanged, laneChange(gone, to)); err != nil {
					return err
				}
			}
			if finished(Category(to.Category)) {
				if err := s.settleTaskWaits(ctx, actor.OrgID, tasks); err != nil {
					return err
				}
			}
		}
		if err := store.DeleteWorkLane(ctx, s.deps.DB, gone.ID); err != nil {
			return fmt.Errorf("work: delete lane: %w", err)
		}
		return s.record(ctx, actor, subject{}, EventLaneDeleted,
			LaneData{LaneID: gone.ID, Name: gone.Name, Category: Category(gone.Category), MovedToLaneID: in.MoveToLaneID})
	})
}

func laneChange(from, to *store.WorkLane) TaskLaneChangedData {
	return TaskLaneChangedData{
		FromLaneID: from.ID, FromLaneName: from.Name, FromCategory: Category(from.Category),
		ToLaneID: to.ID, ToLaneName: to.Name, ToCategory: Category(to.Category),
	}
}

// finished is a category a task is over in.
func finished(c Category) bool { return c == CategoryDone || c == CategoryDropped }
