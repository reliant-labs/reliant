// Copyright (c) 2026 Reliant Labs

package work

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/reliant-labs/reliant/internal/store"
)

// What each work_events row's data holds (dev-docs/design/work.md, "History").
// task.* triggers will expose it, so a key keeps its meaning once shipped:
// add keys, never rename or reuse one. Data never names a chat or run, and
// never copies a description, a comment, or a private link's title or URL.

// TaskCreatedData is task.created.
type TaskCreatedData struct {
	// ViaChat says an agent in a chat created it.
	ViaChat  bool     `json:"via_chat"`
	LaneID   string   `json:"lane_id"`
	LaneName string   `json:"lane_name"`
	Category Category `json:"category"`
}

// TaskUpdatedData is task.updated. Fields are of title, description,
// done_when, priority, goal_id, tag_ids and project_ids.
type TaskUpdatedData struct {
	Fields []string `json:"fields"`
	// Priority is the new one, when it changed.
	Priority Priority `json:"priority,omitempty"`
}

// TaskLaneChangedData is task.lane_changed, the lanes' names as they were.
type TaskLaneChangedData struct {
	FromLaneID   string   `json:"from_lane_id"`
	FromLaneName string   `json:"from_lane_name"`
	FromCategory Category `json:"from_category"`
	ToLaneID     string   `json:"to_lane_id"`
	ToLaneName   string   `json:"to_lane_name"`
	ToCategory   Category `json:"to_category"`
}

// TaskAssignedData is task.assigned; both are empty when unassigned.
type TaskAssignedData struct {
	AssigneeKind AssigneeKind `json:"assignee_kind"`
	AssigneeID   string       `json:"assignee_id"`
}

// WaitChange is what happened to a wait.
type WaitChange string

// WaitChange values.
const (
	WaitAdded     WaitChange = "added"
	WaitCleared   WaitChange = "cleared"
	WaitAnswered  WaitChange = "answered"
	WaitTakenOver WaitChange = "taken_over"
)

// TaskWaitingChangedData is task.waiting_changed.
type TaskWaitingChangedData struct {
	Change       WaitChange `json:"change"`
	Kind         WaitKind   `json:"kind"`
	OnTaskNumber int64      `json:"on_task_number,omitempty"`
	OnUserID     string     `json:"on_user_id,omitempty"`
	Role         string     `json:"role,omitempty"`
}

// CommentData is task.commented and goal.commented.
type CommentData struct {
	CommentID string `json:"comment_id"`
}

// LinkData is task.linked, task.unlinked, goal.linked and goal.unlinked. Ref
// is kept for pull_request and url links only.
type LinkData struct {
	Kind LinkKind `json:"kind"`
	Ref  string   `json:"ref,omitempty"`
}

// ClaimData is task.claimed, task.claim_finished, task.claim_released and
// task.claim_failed. Outcome is how the claim ended (done, failed, released,
// lapsed); task.claimed has none.
type ClaimData struct {
	Role       string     `json:"role"`
	HolderKind HolderKind `json:"holder_kind"`
	Outcome    ClaimState `json:"outcome,omitempty"`
	Reason     string     `json:"reason,omitempty"`
}

// GoalCreatedData is goal.created.
type GoalCreatedData struct {
	ParentGoalID string `json:"parent_goal_id,omitempty"`
}

// GoalUpdatedData is goal.updated. Fields are of title, description,
// done_when, owner_user_id, due_on, parent_goal_id, closed and tag_ids.
type GoalUpdatedData struct {
	Fields []string `json:"fields"`
	// Closed is set when the goal was closed (true) or reopened (false).
	Closed *bool `json:"closed,omitempty"`
}

// LaneData is lane.created, lane.updated and lane.deleted.
type LaneData struct {
	LaneID   string   `json:"lane_id"`
	Name     string   `json:"name"`
	Category Category `json:"category"`
	// MovedToLaneID is where a deleted lane's tasks went.
	MovedToLaneID string `json:"moved_to_lane_id,omitempty"`
}

// LaneReorderedData is lane.reordered.
type LaneReorderedData struct {
	LaneIDs []string `json:"lane_ids"`
}

// TagData is tag.created, tag.updated and tag.deleted.
type TagData struct {
	TagID       string `json:"tag_id"`
	Name        string `json:"name"`
	ParentTagID string `json:"parent_tag_id,omitempty"`
}

// linkData keeps a link's ref only where it names nothing private.
func linkData(kind LinkKind, ref string) LinkData {
	d := LinkData{Kind: kind}
	if kind == LinkPullRequest || kind == LinkURL {
		d.Ref = ref
	}
	return d
}

// subject is what an event is about: a task, a goal, or (neither) the board.
type subject struct{ taskID, goalID string }

func onTask(id string) subject { return subject{taskID: id} }
func onGoal(id string) subject { return subject{goalID: id} }

// record writes one event, in the caller's transaction.
func (s *service) record(ctx context.Context, a Actor, on subject, typ EventType, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("work: encode %s: %w", typ, err)
	}
	// Named columns: seq is the database's own, which a generated insert
	// would write.
	_, err = s.deps.DB.Exec(ctx, `INSERT INTO work_events
		(id, org_id, task_id, goal_id, type, actor_kind, actor_user_id, actor_run_id, actor_workflow, data, occurred_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		newID(), a.OrgID, nullable(on.taskID), nullable(on.goalID), string(typ), string(a.Kind), a.UserID, a.RunID, a.WorkflowName,
		string(raw), s.now())
	if err != nil {
		return fmt.Errorf("work: record %s: %w", typ, err)
	}
	return nil
}

// ListEvents implements Service.
func (s *service) ListEvents(ctx context.Context, actor Actor, in ListEventsInput) (EventPage, error) {
	if err := s.admit(ctx, actor); err != nil {
		return EventPage{}, err
	}
	p, err := pageOf(in.Page)
	if err != nil {
		return EventPage{}, err
	}
	if in.TaskID != "" && in.GoalID != "" {
		return EventPage{}, invalid("goal_id", "a task's history or a goal's, not both")
	}
	if err := s.requireSubject(ctx, actor.OrgID, in.TaskID, in.GoalID); err != nil {
		return EventPage{}, err
	}
	var found []*store.WorkEvent
	q := s.deps.DB.Bun().NewSelect().Model(&found).Where("org_id = ?", actor.OrgID)
	if in.TaskID != "" {
		q = q.Where("task_id = ?", in.TaskID)
	}
	if in.GoalID != "" {
		q = q.Where("goal_id = ?", in.GoalID)
	}
	total, err := q.OrderExpr("occurred_at DESC, seq DESC").Limit(p.limit).Offset(p.offset).ScanAndCount(ctx)
	if err != nil {
		return EventPage{}, fmt.Errorf("work: list events: %w", err)
	}
	out := EventPage{Events: make([]Event, 0, len(found)), PageResult: p.result(len(found), total)}
	for _, r := range found {
		var data map[string]any
		if err := json.Unmarshal(r.Data, &data); err != nil {
			return EventPage{}, fmt.Errorf("work: decode event %s: %w", r.ID, err)
		}
		out.Events = append(out.Events, Event{
			ID: r.ID, TaskID: deref(r.TaskID), GoalID: deref(r.GoalID), Type: EventType(r.Type),
			Actor: Author{Kind: ActorKind(r.ActorKind), UserID: r.ActorUserID, WorkflowName: r.ActorWorkflow},
			Data:  data, OccurredAt: r.OccurredAt,
		})
	}
	return out, nil
}

// requireSubject refuses a task or goal id that is not the org's; "" names
// none.
func (s *service) requireSubject(ctx context.Context, orgID, taskID, goalID string) error {
	if taskID != "" {
		if _, err := row[store.WorkTask](ctx, s.deps.DB, orgID, taskID, "task", ""); err != nil {
			return err
		}
	}
	if goalID != "" {
		if _, err := row[store.WorkGoal](ctx, s.deps.DB, orgID, goalID, "goal", ""); err != nil {
			return err
		}
	}
	return nil
}
