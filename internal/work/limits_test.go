// Copyright (c) 2026 Reliant Labs

package work_test

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/work"
)

// refused requires err to be a limit, worded for actor.
func refused(t *testing.T, actor work.Actor, err error) {
	t.Helper()
	require.ErrorIs(t, err, work.ErrLimit)
	status := svcerr.ToConnect(err)
	assert.Equal(t, connect.CodeResourceExhausted, status.Code())
	assert.Equal(t, errreason.WorkLimit, status.Meta().Get(svcerr.ReasonHeader))
	assert.Equal(t, !actor.Person(), strings.Contains(status.Message(), "Trying again will not help"), status.Message())
}

func (w *world) newTask(a work.Actor, title string) error {
	_, err := w.svc.CreateTask(w.ctx, a, work.CreateTaskInput{Title: title})
	return err
}

// triage fills the org's triage lane with n tasks made by kind.
func (w *world) triage(kind work.ActorKind, n int) {
	w.t.Helper()
	lane := w.lanes(ann)[work.CategoryTriage].ID
	w.exec(`INSERT INTO work_tasks (id, org_id, number, title, lane_id, position, source, created_by_kind, created_by_user_id)
		SELECT $1 || '-' || n, $2, 1000000 + n + $6::int, 'seeded', $3, n, 'reliant', $1, $4 FROM generate_series(1, $5::int) n`,
		string(kind), acme, lane, alice, n, map[work.ActorKind]int{work.ActorAgent: 0, work.ActorPerson: 100000}[kind])
}

// Agents stop when their proposals fill triage. People file as before, and
// dropping a proposal makes room.
func TestAgentsTasksInTriageAreLimited(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	agent := w.agent(alice, acme, "builder")
	w.task(ann, "a person's", work.CategoryTriage)
	w.triage(work.ActorPerson, 20)
	w.triage(work.ActorAgent, work.MaxAgentTriageTasks-1)

	require.NoError(t, w.newTask(agent, "the last that fits"))
	refused(t, agent, w.newTask(agent, "one too many"))
	require.NoError(t, w.newTask(ann, "a person files all the same"))

	w.exec(`UPDATE work_tasks SET lane_id = $1 WHERE id = 'agent-1'`, w.lanes(ann)[work.CategoryDropped].ID)
	require.NoError(t, w.newTask(agent, "there is room again"))
}

// A refused task takes no number.
func TestAgentsStopAtTheTaskNumberCeiling(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	agent := w.agent(alice, acme, "builder")
	w.exec(`INSERT INTO work_org_counters (org_id, last_task_number) VALUES ($1, $2)`, acme, work.MaxAgentTasks-1)

	last, err := w.svc.CreateTask(w.ctx, agent, work.CreateTaskInput{Title: "the last"})
	require.NoError(t, err)
	assert.EqualValues(t, work.MaxAgentTasks, last.Number)
	refused(t, agent, w.newTask(agent, "one too many"))

	next, err := w.svc.CreateTask(w.ctx, ann, work.CreateTaskInput{Title: "a person's"})
	require.NoError(t, err)
	assert.EqualValues(t, work.MaxAgentTasks+1, next.Number)
}

func TestLanesAreLimited(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	lanes, err := w.svc.ListLanes(w.ctx, ann)
	require.NoError(t, err)
	have := len(lanes)
	w.exec(`INSERT INTO work_lanes (id, org_id, name, category, position)
		SELECT 'l-' || n, $1, 'lane ' || n, 'ready', 1000 + n FROM generate_series(1, $2::int) n`, acme, work.MaxLanes-have-1)

	add := func(name string) error {
		_, err := w.svc.CreateLane(w.ctx, ann, work.CreateLaneInput{Name: name, Category: work.CategoryReady})
		return err
	}
	require.NoError(t, add("the last"))
	refused(t, ann, add("one too many"))
}

// Agents stop at the limit of tags, open goals, links and waits; people have
// as much room again.
func TestAgentsStopWherePeopleHaveRoomLeft(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	agent := w.agent(alice, acme, "builder")
	task, other := w.task(ann, "busy", work.CategoryReady), w.task(ann, "waited on", work.CategoryReady)

	n := 0
	name := func() string { n++; return fmt.Sprintf("new %d", n) }
	kinds := []struct {
		name  string
		limit int
		seed  func(from, to int)
		add   func(work.Actor) error
	}{
		{
			name: "tags", limit: work.MaxTags,
			seed: func(from, to int) {
				w.exec(`INSERT INTO work_tags (id, org_id, name) SELECT 't-' || n, $1, 'tag ' || n FROM generate_series($2::int, $3::int) n`, acme, from, to)
			},
			add: func(a work.Actor) error {
				_, err := w.svc.CreateTag(w.ctx, a, work.CreateTagInput{Name: name()})
				return err
			},
		},
		{
			name: "open goals", limit: work.MaxOpenGoals,
			seed: func(from, to int) {
				w.exec(`INSERT INTO work_goals (id, org_id, title, created_by_kind, created_by_user_id)
					SELECT 'g-' || n, $1, 'goal ' || n, 'agent', $2 FROM generate_series($3::int, $4::int) n`, acme, alice, from, to)
			},
			add: func(a work.Actor) error {
				_, err := w.svc.CreateGoal(w.ctx, a, work.CreateGoalInput{Title: name()})
				return err
			},
		},
		{
			name: "links", limit: work.MaxLinks,
			seed: func(from, to int) {
				w.exec(`INSERT INTO work_links (id, org_id, task_id, kind, ref, created_by_kind, created_by_user_id)
					SELECT 'k-' || n, $1, $2, 'url', 'https://example.com/' || n, 'agent', $3 FROM generate_series($4::int, $5::int) n`, acme, task.ID, alice, from, to)
			},
			add: func(a work.Actor) error {
				_, err := w.svc.AddLink(w.ctx, a, work.AddLinkInput{TaskID: task.ID, Kind: work.LinkURL, Ref: "https://example.com/" + strings.ReplaceAll(name(), " ", "-")})
				return err
			},
		},
		{
			name: "open waits", limit: work.MaxOpenWaits,
			seed: func(from, to int) {
				w.exec(`INSERT INTO work_waits (id, org_id, task_id, kind, note, created_by_kind)
					SELECT 'w-' || n, $1, $2, 'condition', 'until ' || n, 'agent' FROM generate_series($3::int, $4::int) n`, acme, task.ID, from, to)
			},
			add: func(a work.Actor) error {
				_, err := w.svc.AddWait(w.ctx, a, work.AddWaitInput{TaskID: task.ID, Kind: work.WaitCondition, Note: name()})
				return err
			},
		},
	}
	for _, k := range kinds {
		k.seed(1, k.limit-1)
		require.NoError(t, k.add(agent), "%s: the last an agent adds", k.name)
		refused(t, agent, k.add(agent))
		require.NoError(t, k.add(ann), "%s: a person adds past the agents' limit", k.name)
		k.seed(k.limit+2, work.PeopleHeadroom*k.limit)
		refused(t, ann, k.add(ann))
	}

	// The wait repeated failures add takes none of that room.
	spare := w.task(ann, "failing", work.CategoryReady)
	w.exec(`INSERT INTO work_waits (id, org_id, task_id, kind, role, created_by_kind)
		SELECT 'f-' || n, $1, $2, 'attempts', 'r-' || n, 'system' FROM generate_series(1, $3::int) n`, acme, spare.ID, work.MaxOpenWaits)
	_, err := w.svc.AddWait(w.ctx, agent, work.AddWaitInput{TaskID: spare.ID, Kind: work.WaitCondition, Note: "all the same"})
	require.NoError(t, err)

	// A full task still takes what it already has: the same link again.
	again, err := w.svc.AddLink(w.ctx, agent, work.AddLinkInput{TaskID: task.ID, Kind: work.LinkURL, Ref: "https://example.com/1"})
	require.NoError(t, err)
	assert.Equal(t, "k-1", again.ID)
	// And the waits are the task's own: another task takes them.
	_, err = w.svc.AddWait(w.ctx, agent, work.AddWaitInput{TaskID: other.ID, Kind: work.WaitCondition, Note: "elsewhere"})
	require.NoError(t, err)
}

// A closed goal makes room for another.
func TestClosedGoalsDoNotCount(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	agent := w.agent(alice, acme, "builder")
	w.exec(`INSERT INTO work_goals (id, org_id, title, created_by_kind, created_by_user_id, closed_at)
		SELECT 'g-' || n, $1, 'goal ' || n, 'agent', $2, CASE WHEN n <= 10 THEN now() END
		FROM generate_series(1, $3::int) n`, acme, alice, work.MaxOpenGoals+9)

	add := func() error {
		_, err := w.svc.CreateGoal(w.ctx, agent, work.CreateGoalInput{Title: "new"})
		return err
	}
	require.NoError(t, add())
	refused(t, agent, add())
}

func TestReopeningGoalsRespectsThePeopleLimit(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	goal, err := w.svc.CreateGoal(w.ctx, ann, work.CreateGoalInput{Title: "to reopen"})
	require.NoError(t, err)
	closed, err := w.svc.UpdateGoal(w.ctx, ann, work.UpdateGoalInput{
		GoalID: goal.ID, ExpectedVersion: goal.Version, Closed: ptr(true),
	})
	require.NoError(t, err)
	w.exec(`INSERT INTO work_goals (id, org_id, title, created_by_kind, created_by_user_id)
		SELECT 'g-' || n, $1, 'goal ' || n, 'person', $2 FROM generate_series(1, $3::int) n`,
		acme, alice, work.PeopleHeadroom*work.MaxOpenGoals)

	reopen := work.UpdateGoalInput{GoalID: goal.ID, ExpectedVersion: closed.Version, Closed: ptr(false)}
	_, err = w.svc.UpdateGoal(w.ctx, ann, reopen)
	refused(t, ann, err)
	unchanged, err := w.svc.GetGoal(w.ctx, ann, goal.ID)
	require.NoError(t, err)
	assert.NotNil(t, unchanged.Goal.ClosedAt)
	assert.Equal(t, closed.Version, unchanged.Goal.Version)

	// Updating or explicitly keeping an already-open goal open needs no room.
	open, err := w.svc.GetGoal(w.ctx, ann, "g-1")
	require.NoError(t, err)
	updated, err := w.svc.UpdateGoal(w.ctx, ann, work.UpdateGoalInput{
		GoalID: open.Goal.ID, ExpectedVersion: open.Goal.Version, Title: ptr("still open"),
	})
	require.NoError(t, err)
	noOp, err := w.svc.UpdateGoal(w.ctx, ann, work.UpdateGoalInput{
		GoalID: updated.ID, ExpectedVersion: updated.Version, Closed: ptr(false),
	})
	require.NoError(t, err)
	assert.Equal(t, updated.Version, noOp.Version)
	_, err = w.svc.UpdateGoal(w.ctx, ann, work.UpdateGoalInput{
		GoalID: updated.ID, ExpectedVersion: updated.Version, Closed: ptr(true),
	})
	require.NoError(t, err)

	reopened, err := w.svc.UpdateGoal(w.ctx, ann, reopen)
	require.NoError(t, err)
	assert.Nil(t, reopened.ClosedAt)
	assert.Equal(t, closed.Version+1, reopened.Version)
}

func TestAgentCommentsAreLimited(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	agent := w.agent(alice, acme, "builder")
	task := w.task(ann, "discussed", work.CategoryReady)
	goal, err := w.svc.CreateGoal(w.ctx, ann, work.CreateGoalInput{Title: "discussed too"})
	require.NoError(t, err)

	for _, on := range []struct{ column, task, goal string }{
		{"task_id", task.ID, ""},
		{"goal_id", "", goal.ID},
	} {
		seed := func(kind work.ActorKind, n int) {
			w.exec(`INSERT INTO work_comments (id, org_id, `+on.column+`, author_kind, author_user_id, body)
				SELECT gen_random_uuid()::text, $1, $2, $3, $4, 'seeded' FROM generate_series(1, $5::int)`,
				acme, on.task+on.goal, string(kind), alice, n)
		}
		add := func(a work.Actor) error {
			_, err := w.svc.AddComment(w.ctx, a, work.AddCommentInput{TaskID: on.task, GoalID: on.goal, Body: "more"})
			return err
		}
		// People's comments are not the agents'.
		seed(work.ActorPerson, work.MaxAgentComments)
		seed(work.ActorAgent, work.MaxAgentComments-1)
		require.NoError(t, add(agent), on.column)
		refused(t, agent, add(agent))
		require.NoError(t, add(ann), on.column)
	}
}

// Creates that race at a limit admit only what fits: one of them.
func TestRacingCreatesStopAtTheLimit(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	agent := w.agent(alice, acme, "builder")
	task := w.task(ann, "raced", work.CategoryReady)
	w.triage(work.ActorAgent, work.MaxAgentTriageTasks-1)
	w.exec(`INSERT INTO work_tags (id, org_id, name) SELECT 't-' || n, $1, 'tag ' || n FROM generate_series(1, $2::int) n`, acme, work.MaxTags-1)
	w.exec(`INSERT INTO work_goals (id, org_id, title, created_by_kind, created_by_user_id)
		SELECT 'g-' || n, $1, 'goal ' || n, 'agent', $2 FROM generate_series(1, $3::int) n`, acme, alice, work.MaxOpenGoals-1)
	w.exec(`INSERT INTO work_links (id, org_id, task_id, kind, ref, created_by_kind, created_by_user_id)
		SELECT 'k-' || n, $1, $2, 'url', 'https://example.com/' || n, 'agent', $3 FROM generate_series(1, $4::int) n`, acme, task.ID, alice, work.MaxLinks-1)
	w.exec(`INSERT INTO work_waits (id, org_id, task_id, kind, note, created_by_kind)
		SELECT 'w-' || n, $1, $2, 'condition', 'until ' || n, 'agent' FROM generate_series(1, $3::int) n`, acme, task.ID, work.MaxOpenWaits-1)
	w.exec(`INSERT INTO work_comments (id, org_id, task_id, author_kind, author_user_id, body)
		SELECT 'c-' || n, $1, $2, 'agent', $3, 'seeded' FROM generate_series(1, $4::int) n`, acme, task.ID, alice, work.MaxAgentComments-1)

	for name, create := range map[string]func(i string) error{
		"tasks": func(i string) error { return w.newTask(agent, i) },
		"tags": func(i string) error {
			_, err := w.svc.CreateTag(w.ctx, agent, work.CreateTagInput{Name: i})
			return err
		},
		"goals": func(i string) error {
			_, err := w.svc.CreateGoal(w.ctx, agent, work.CreateGoalInput{Title: i})
			return err
		},
		"links": func(i string) error {
			_, err := w.svc.AddLink(w.ctx, agent, work.AddLinkInput{TaskID: task.ID, Kind: work.LinkURL, Ref: "https://example.com/raced-" + i})
			return err
		},
		"waits": func(i string) error {
			_, err := w.svc.AddWait(w.ctx, agent, work.AddWaitInput{TaskID: task.ID, Kind: work.WaitCondition, Note: "raced " + i})
			return err
		},
		"comments": func(i string) error {
			_, err := w.svc.AddComment(w.ctx, agent, work.AddCommentInput{TaskID: task.ID, Body: i})
			return err
		},
	} {
		const racers = 8
		errs := make([]error, racers)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range racers {
			wg.Go(func() {
				<-start
				errs[i] = create(fmt.Sprintf("%s %d", name, i))
			})
		}
		close(start)
		wg.Wait()

		admitted := 0
		for _, err := range errs {
			if err == nil {
				admitted++
				continue
			}
			assert.True(t, errors.Is(err, work.ErrLimit), "%s: %v", name, err)
		}
		assert.Equal(t, 1, admitted, name)
	}
}
