// Copyright (c) 2026 Reliant Labs

package work

import (
	"context"
	"fmt"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/store"
)

// What keeps a board within its limits (contract.go). Every check runs in the
// creating transaction, under a lock that every create of the same kind on the
// same thing takes, so two creates at a limit admit one.

// limitFor is where actor stops, of a limit agents stop at.
func limitFor(actor Actor, limit int) int {
	if actor.Person() {
		return limit * PeopleHeadroom
	}
	return limit
}

// full refuses a create. An agent is also told not to try again, and what it
// can do instead.
func full(actor Actor, what, person, agent string) error {
	instead := person
	if !actor.Person() {
		instead = "Trying again will not help: " + agent
	}
	return svcerr.WithReason(svcerr.WithMessage(ErrLimit, what+". "+instead), errreason.WorkLimit)
}

// countUpTo counts the rows query selects, reading no more than limit.
func (s *service) countUpTo(ctx context.Context, limit int, query string, args ...any) (int, error) {
	var n int
	err := s.deps.DB.Bun().NewRaw("SELECT count(*) FROM ("+query+" LIMIT ?) AS counted", append(args, limit)...).Scan(ctx, &n)
	if err != nil {
		return 0, fmt.Errorf("work: count against a limit: %w", err)
	}
	return n, nil
}

// lockSubject holds the task or goal until the transaction ends, so what is
// counted on it does not change underneath.
func (s *service) lockSubject(ctx context.Context, orgID string, on subject) error {
	if on.taskID != "" {
		_, err := s.lockTask(ctx, orgID, on.taskID)
		return err
	}
	_, err := row[store.WorkGoal](ctx, s.deps.DB, orgID, on.goalID, "goal", "NO KEY UPDATE")
	return err
}

// column is the comments' and links' column that names the subject, and its id.
func (on subject) column() (name, id string) {
	if on.taskID != "" {
		return "task_id", on.taskID
	}
	return "goal_id", on.goalID
}

func (on subject) noun() string {
	if on.taskID != "" {
		return "task"
	}
	return "goal"
}

// roomForTriageTask refuses an agent's new task once agents' proposals fill
// triage. The caller holds the board lock.
func (s *service) roomForTriageTask(ctx context.Context, actor Actor, lanes []*store.WorkLane) error {
	if actor.Person() {
		return nil
	}
	var triage []string
	for _, l := range lanes {
		if Category(l.Category) == CategoryTriage {
			triage = append(triage, l.ID)
		}
	}
	held := 0
	// A lane at a time, each a range of work_tasks_board_idx.
	for _, lane := range triage {
		n, err := s.countUpTo(ctx, MaxAgentTriageTasks-held,
			"SELECT 1 FROM work_tasks WHERE org_id = ? AND lane_id = ? AND created_by_kind = 'agent'", actor.OrgID, lane)
		if err != nil {
			return err
		}
		if held += n; held >= MaxAgentTriageTasks {
			return full(actor, fmt.Sprintf("Triage already holds %d tasks that agents created, the most it takes", MaxAgentTriageTasks),
				"", "a person needs to accept or drop some first.")
		}
	}
	return nil
}

// roomForGoal refuses a goal past the organization's open ones. The caller
// holds the board lock.
func (s *service) roomForGoal(ctx context.Context, actor Actor) error {
	limit := limitFor(actor, MaxOpenGoals)
	n, err := s.countUpTo(ctx, limit, "SELECT 1 FROM work_goals WHERE org_id = ? AND closed_at IS NULL", actor.OrgID)
	if err != nil || n < limit {
		return err
	}
	return full(actor, fmt.Sprintf("The organization has %d open goals, the most it may hold", limit),
		"Close one to add another.", "use an existing goal, or ask a person to close some.")
}

// roomForComment refuses an agent's comment past those agents may leave on one
// task or goal. The caller holds the subject's lock.
func (s *service) roomForComment(ctx context.Context, actor Actor, on subject) error {
	column, id := on.column()
	n, err := s.countUpTo(ctx, MaxAgentComments,
		"SELECT 1 FROM work_comments WHERE org_id = ? AND "+column+" = ? AND author_kind = 'agent'", actor.OrgID, id)
	if err != nil || n < MaxAgentComments {
		return err
	}
	return full(actor, fmt.Sprintf("This %s has %d comments by agents, the most it takes", on.noun(), MaxAgentComments),
		"", "leave it, and tell the person you act for.")
}

// checkLinkCount refuses a link just added that takes the subject past its
// limit; the transaction then rolls it back. Checked after the insert, so
// adding a link that is already there is not refused. The caller holds the
// subject's lock.
func (s *service) checkLinkCount(ctx context.Context, actor Actor, on subject) error {
	limit := limitFor(actor, MaxLinks)
	column, id := on.column()
	n, err := s.countUpTo(ctx, limit+1, "SELECT 1 FROM work_links WHERE org_id = ? AND "+column+" = ?", actor.OrgID, id)
	if err != nil || n <= limit {
		return err
	}
	return full(actor, fmt.Sprintf("This %s has %d links, the most it may hold", on.noun(), limit),
		"Remove one to add another.", "remove a link that no longer matters, or leave this one out.")
}

// roomForWait refuses a wait past the task's open ones. The caller holds the
// task's lock. The waits repeated failures add (claims.go) are neither refused
// nor counted, so a run that keeps failing takes nobody's room.
func (s *service) roomForWait(ctx context.Context, actor Actor, taskID string) error {
	limit := limitFor(actor, MaxOpenWaits)
	n, err := s.countUpTo(ctx, limit, "SELECT 1 FROM work_waits WHERE org_id = ? AND task_id = ? AND cleared_at IS NULL AND kind <> 'attempts'", actor.OrgID, taskID)
	if err != nil || n < limit {
		return err
	}
	return full(actor, fmt.Sprintf("The task has %d open waits, the most it may hold", limit),
		"Clear one to add another.", "say what else it waits on in a comment instead.")
}
