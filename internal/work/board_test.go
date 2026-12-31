// Copyright (c) 2026 Reliant Labs

package work_test

import (
	"context"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/work"
)

func TestTask_AnAgentsTaskStartsInTriage(t *testing.T) {
	w := newWorld(t)
	run := w.agent(alice, acme, "planner")
	ready := w.lanes(ann)[work.CategoryReady]

	task, err := w.svc.CreateTask(w.ctx, run, work.CreateTaskInput{Title: "do me next", LaneID: ready.ID, Priority: work.PriorityUrgent})
	require.NoError(t, err)
	assert.Equal(t, work.CategoryTriage, task.Category, "whatever lane it asked for")
	assert.Equal(t, work.Author{Kind: work.ActorAgent, UserID: alice, WorkflowName: "planner"}, task.CreatedBy)

	accept := func(a work.Actor) error {
		_, err := w.svc.MoveTask(w.ctx, a, work.MoveTaskInput{TaskID: task.ID, ExpectedVersion: task.Version, LaneID: ready.ID})
		return err
	}
	assert.ErrorIs(t, accept(run), work.ErrTriage)
	assert.ErrorIs(t, accept(w.agent(alice, acme, "other")), work.ErrTriage)
	// A trigger's unsteered run may.
	unattended := w.agent(alice, acme, "nightly")
	unattended.MayAccept = true
	require.NoError(t, accept(unattended))

	// Its task still starts in triage.
	other, err := w.svc.CreateTask(w.ctx, unattended, work.CreateTaskInput{Title: "and me", LaneID: ready.ID})
	require.NoError(t, err)
	assert.Equal(t, work.CategoryTriage, other.Category)
}

func TestLaunchMayAccept(t *testing.T) {
	id := "trigger-1"
	for kind, want := range map[core.TriggerEventKind]bool{
		core.TriggerEventKindSchedule: true, core.TriggerEventKindWebhook: true, core.TriggerEventKindIntegration: true,
		core.TriggerEventKindWorkflowEvent: true, core.TriggerEventKindChatStart: false,
		core.TriggerEventKindAgentStartRun: false, core.TriggerEventKindBuilderTest: false, core.TriggerEventKindManualRun: false,
	} {
		assert.Equal(t, want, work.LaunchMayAccept(&core.TriggerEvent{TriggerID: &id, Kind: kind}), "%v", kind)
		assert.False(t, work.LaunchMayAccept(&core.TriggerEvent{Kind: kind}), "no trigger: %v", kind)
	}
	assert.False(t, work.LaunchMayAccept(nil))
}

func TestTask_AStaleVersionIsRefused(t *testing.T) {
	w := newWorld(t)
	task := w.task(ann, "title", work.CategoryReady)
	updated, err := w.svc.UpdateTask(w.ctx, ann, work.UpdateTaskInput{
		TaskID: task.ID, ExpectedVersion: task.Version, Title: ptr("renamed"), Priority: ptr(work.PriorityHigh),
		Assignee: &work.Assignee{Kind: work.AssigneePerson, ID: bob},
	})
	require.NoError(t, err)
	assert.Equal(t, task.Version+1, updated.Version)
	assert.Equal(t, &work.Assignee{Kind: work.AssigneePerson, ID: bob}, updated.Assignee)

	_, err = w.svc.UpdateTask(w.ctx, ben, work.UpdateTaskInput{TaskID: task.ID, ExpectedVersion: task.Version, Title: ptr("over you")})
	assert.ErrorIs(t, err, work.ErrStaleVersion)
	_, err = w.svc.MoveTask(w.ctx, ben, work.MoveTaskInput{TaskID: task.ID, ExpectedVersion: task.Version, LaneID: task.LaneID})
	assert.ErrorIs(t, err, work.ErrStaleVersion)
	assert.Equal(t, "renamed", w.get(ann, task.ID).Task.Title)

	// Changing nothing writes nothing.
	same, err := w.svc.UpdateTask(w.ctx, ann, work.UpdateTaskInput{TaskID: task.ID, ExpectedVersion: updated.Version, Title: ptr("renamed")})
	require.NoError(t, err)
	assert.Equal(t, updated.Version, same.Version)
	assert.Len(t, w.events(ann, task.ID, work.EventTaskUpdated), 1)

	unassigned, err := w.svc.UpdateTask(w.ctx, ann, work.UpdateTaskInput{TaskID: task.ID, ExpectedVersion: updated.Version, Assignee: &work.Assignee{}})
	require.NoError(t, err)
	assert.Nil(t, unassigned.Assignee)
	_, err = w.svc.UpdateTask(w.ctx, ann, work.UpdateTaskInput{
		TaskID: task.ID, ExpectedVersion: unassigned.Version, Assignee: &work.Assignee{Kind: work.AssigneePerson, ID: carol},
	})
	assert.ErrorIs(t, err, work.ErrInvalidArgument, "only a member of the org is assigned")
}

func TestLanes(t *testing.T) {
	w := newWorld(t)
	seeded, err := w.svc.ListLanes(w.ctx, ann)
	require.NoError(t, err)
	require.Len(t, seeded, 7)
	again, err := w.svc.ListLanes(w.ctx, ben)
	require.NoError(t, err)
	assert.Equal(t, seeded, again, "seeded once")
	byCategory := w.lanes(ann)

	run := w.agent(alice, acme, "tidier")
	_, err = w.svc.CreateLane(w.ctx, run, work.CreateLaneInput{Name: "Mine", Category: work.CategoryReady})
	assert.ErrorIs(t, err, work.ErrPersonOnly)
	assert.ErrorIs(t, w.svc.DeleteLane(w.ctx, run, work.DeleteLaneInput{LaneID: byCategory[work.CategoryReview].ID}), work.ErrPersonOnly)

	// The last lane of triage, ready, done or dropped stays.
	for _, c := range []work.Category{work.CategoryTriage, work.CategoryReady, work.CategoryDone, work.CategoryDropped} {
		err := w.svc.DeleteLane(w.ctx, ann, work.DeleteLaneInput{LaneID: byCategory[c].ID, MoveToLaneID: byCategory[work.CategoryReview].ID})
		assert.ErrorIs(t, err, work.ErrLaneRequired, c)
		_, err = w.svc.UpdateLane(w.ctx, ann, work.UpdateLaneInput{LaneID: byCategory[c].ID, Category: ptr(work.CategoryReview)})
		assert.ErrorIs(t, err, work.ErrLaneRequired, c)
	}
	_, err = w.svc.CreateLane(w.ctx, ann, work.CreateLaneInput{Name: "ready", Category: work.CategoryReady})
	assert.ErrorIs(t, err, work.ErrDuplicate, "names differ by more than case")

	// A lane with tasks goes only with a lane to take them.
	review := byCategory[work.CategoryReview]
	task := w.task(ann, "in review", work.CategoryReview)
	blocked := w.task(ann, "after it", work.CategoryReady)
	w.wait(ann, work.AddWaitInput{TaskID: blocked.ID, Kind: work.WaitTask, OnTaskID: task.ID})
	assert.ErrorIs(t, w.svc.DeleteLane(w.ctx, ann, work.DeleteLaneInput{LaneID: review.ID}), work.ErrLaneHasTasks)
	assert.ErrorIs(t, w.svc.DeleteLane(w.ctx, ann, work.DeleteLaneInput{LaneID: review.ID, MoveToLaneID: review.ID}), work.ErrInvalidArgument)
	require.NoError(t, w.svc.DeleteLane(w.ctx, ann, work.DeleteLaneInput{LaneID: review.ID, MoveToLaneID: byCategory[work.CategoryDone].ID}))
	moved := w.get(ann, task.ID).Task
	assert.Equal(t, work.CategoryDone, moved.Category)
	assert.Equal(t, task.Version+1, moved.Version)
	assert.Empty(t, w.get(ann, blocked.ID).Task.OpenWaits, "the move finished what it waited on")
	changed := w.events(ann, task.ID, work.EventTaskLaneChanged)
	require.Len(t, changed, 1)
	assert.Equal(t, "Review", changed[0].Data["from_lane_name"])

	// An empty lane needs nowhere to go.
	require.NoError(t, w.svc.DeleteLane(w.ctx, ann, work.DeleteLaneInput{LaneID: byCategory[work.CategoryShipping].ID}))

	left, err := w.svc.ListLanes(w.ctx, ann)
	require.NoError(t, err)
	ids := make([]string, len(left))
	for i, l := range left {
		ids[len(left)-1-i] = l.ID
	}
	reordered, err := w.svc.ReorderLanes(w.ctx, ann, ids)
	require.NoError(t, err)
	assert.Equal(t, ids[0], reordered[0].ID)
	_, err = w.svc.ReorderLanes(w.ctx, ann, ids[1:])
	assert.ErrorIs(t, err, work.ErrInvalidArgument)
	_, err = w.svc.ReorderLanes(w.ctx, ann, append(ids[1:], ids[1]))
	assert.ErrorIs(t, err, work.ErrInvalidArgument)
}

func TestGoalsAndTags_NoCyclesAndAtMostFiveDeep(t *testing.T) {
	w := newWorld(t)
	var goals, tags []string
	for i := range work.MaxDepth {
		parentGoal, parentTag := "", ""
		if i > 0 {
			parentGoal, parentTag = goals[i-1], tags[i-1]
		}
		g, err := w.svc.CreateGoal(w.ctx, ann, work.CreateGoalInput{Title: "goal " + strconv.Itoa(i), ParentGoalID: parentGoal})
		require.NoError(t, err)
		tag, err := w.svc.CreateTag(w.ctx, ann, work.CreateTagInput{Name: "tag " + strconv.Itoa(i), ParentTagID: parentTag})
		require.NoError(t, err)
		goals, tags = append(goals, g.ID), append(tags, tag.ID)
	}
	_, err := w.svc.CreateGoal(w.ctx, ann, work.CreateGoalInput{Title: "six", ParentGoalID: goals[4]})
	assert.ErrorIs(t, err, work.ErrTooDeep)
	_, err = w.svc.CreateTag(w.ctx, ann, work.CreateTagInput{Name: "six", ParentTagID: tags[4]})
	assert.ErrorIs(t, err, work.ErrTooDeep)

	reparent := func(goal, parent string) error {
		detail, err := w.svc.GetGoal(w.ctx, ann, goal)
		require.NoError(t, err)
		_, err = w.svc.UpdateGoal(w.ctx, ann, work.UpdateGoalInput{GoalID: goal, ExpectedVersion: detail.Goal.Version, ParentGoalID: &parent})
		return err
	}
	for i := range 3 {
		assert.ErrorIs(t, reparent(goals[0], goals[i]), work.ErrCycle, "under %d", i)
		_, err = w.svc.UpdateTag(w.ctx, ann, work.UpdateTagInput{TagID: tags[0], ParentTagID: &tags[i]})
		assert.ErrorIs(t, err, work.ErrCycle, "under %d", i)
	}
	// A subtree brings its height with it.
	spare, err := w.svc.CreateGoal(w.ctx, ann, work.CreateGoalInput{Title: "spare"})
	require.NoError(t, err)
	assert.ErrorIs(t, reparent(goals[0], spare.ID), work.ErrTooDeep)
	require.NoError(t, reparent(goals[1], spare.ID))

	// A tag with tags under it stays; a name is taken once under one parent.
	assert.ErrorIs(t, w.svc.DeleteTag(w.ctx, ann, tags[0]), work.ErrConflict)
	task := w.task(ann, "tagged", work.CategoryReady, func(in *work.CreateTaskInput) { in.TagIDs = []string{tags[4]} })
	require.NoError(t, w.svc.DeleteTag(w.ctx, ann, tags[4]))
	assert.Empty(t, w.get(ann, task.ID).Task.TagIDs)
	_, err = w.svc.CreateTag(w.ctx, ann, work.CreateTagInput{Name: "TAG 0"})
	assert.ErrorIs(t, err, work.ErrDuplicate)
	_, err = w.svc.CreateTag(w.ctx, ann, work.CreateTagInput{Name: "tag 0", ParentTagID: tags[0]})
	assert.NoError(t, err, "the same name under another parent")
}

func TestGoal_ProgressAndFiltersCountDescendants(t *testing.T) {
	w := newWorld(t)
	parent, err := w.svc.CreateGoal(w.ctx, ann, work.CreateGoalInput{Title: "parent", OwnerUserID: bob, DueOn: "2026-09-30"})
	require.NoError(t, err)
	assert.Equal(t, "2026-09-30", parent.DueOn)
	child, err := w.svc.CreateGoal(w.ctx, ann, work.CreateGoalInput{Title: "child", ParentGoalID: parent.ID})
	require.NoError(t, err)
	top, err := w.svc.CreateTag(w.ctx, ann, work.CreateTagInput{Name: "area"})
	require.NoError(t, err)
	under, err := w.svc.CreateTag(w.ctx, ann, work.CreateTagInput{Name: "billing", ParentTagID: top.ID})
	require.NoError(t, err)

	in := func(goal string) func(*work.CreateTaskInput) {
		return func(c *work.CreateTaskInput) { c.GoalID = goal }
	}
	w.task(ann, "done", work.CategoryDone, in(parent.ID))
	w.task(ann, "open", work.CategoryReady, in(parent.ID))
	w.task(ann, "dropped", work.CategoryDropped, in(parent.ID))
	deep := w.task(ann, "deep", work.CategoryReady, in(child.ID), func(c *work.CreateTaskInput) { c.TagIDs = []string{under.ID} })

	got, err := w.svc.GetGoal(w.ctx, ann, parent.ID)
	require.NoError(t, err)
	assert.Equal(t, int32(1), got.Goal.TasksDone)
	assert.Equal(t, int32(3), got.Goal.TasksTotal, "dropped tasks count in neither")

	count := func(f work.TaskFilter) int32 {
		page, err := w.svc.ListTasks(w.ctx, ann, work.ListTasksInput{Filter: f})
		require.NoError(t, err)
		return page.TotalCount
	}
	assert.Equal(t, int32(4), count(work.TaskFilter{GoalID: parent.ID}))
	assert.Equal(t, int32(3), count(work.TaskFilter{GoalID: parent.ID, DirectGoalOnly: true}))
	assert.Equal(t, int32(1), count(work.TaskFilter{TagID: top.ID}))
	_, err = w.svc.ListTasks(w.ctx, ann, work.ListTasksInput{Filter: work.TaskFilter{DirectGoalOnly: true}})
	assert.ErrorIs(t, err, work.ErrInvalidArgument)

	// A goal never closes itself, and only a person closes one.
	w.move(ann, deep.ID, work.CategoryDone)
	got, err = w.svc.GetGoal(w.ctx, ann, parent.ID)
	require.NoError(t, err)
	assert.Nil(t, got.Goal.ClosedAt)
	run := w.agent(alice, acme, "closer")
	_, err = w.svc.UpdateGoal(w.ctx, run, work.UpdateGoalInput{GoalID: parent.ID, ExpectedVersion: parent.Version, Closed: ptr(true)})
	assert.ErrorIs(t, err, work.ErrPersonOnly)
	closed, err := w.svc.UpdateGoal(w.ctx, ann, work.UpdateGoalInput{GoalID: parent.ID, ExpectedVersion: parent.Version, Closed: ptr(true)})
	require.NoError(t, err)
	assert.NotNil(t, closed.ClosedAt)
	_, err = w.svc.UpdateGoal(w.ctx, ann, work.UpdateGoalInput{GoalID: parent.ID, ExpectedVersion: parent.Version, Title: ptr("x")})
	assert.ErrorIs(t, err, work.ErrStaleVersion)
	open, err := w.svc.ListGoals(w.ctx, ann, work.ListGoalsInput{})
	require.NoError(t, err)
	assert.Equal(t, int32(1), open.TotalCount)
}

func TestWaits_SeveralAtOnceAndATaskWaitClearsItself(t *testing.T) {
	w := newWorld(t)
	first := w.task(ann, "first", work.CategoryReady)
	second := w.task(ann, "second", work.CategoryReady)
	third := w.task(ann, "third", work.CategoryReady)
	onFirst := w.wait(ann, work.AddWaitInput{TaskID: second.ID, Kind: work.WaitTask, OnTaskID: first.ID})
	w.wait(ann, work.AddWaitInput{TaskID: second.ID, Kind: work.WaitCondition, Note: "the cert"})
	w.wait(ann, work.AddWaitInput{TaskID: third.ID, Kind: work.WaitTask, OnTaskID: second.ID})
	assert.Equal(t, first.Number, onFirst.OnTask.Number)
	assert.Len(t, w.get(ann, second.ID).Task.OpenWaits, 2)

	_, err := w.svc.AddWait(w.ctx, ann, work.AddWaitInput{TaskID: second.ID, Kind: work.WaitTask, OnTaskID: first.ID})
	assert.ErrorIs(t, err, work.ErrDuplicate)
	_, err = w.svc.AddWait(w.ctx, ann, work.AddWaitInput{TaskID: first.ID, Kind: work.WaitTask, OnTaskID: third.ID})
	assert.ErrorIs(t, err, work.ErrCycle, "third waits on second, which waits on first")
	_, err = w.svc.AddWait(w.ctx, ann, work.AddWaitInput{TaskID: first.ID, Kind: work.WaitTask, OnTaskID: first.ID})
	assert.ErrorIs(t, err, work.ErrCycle)

	w.move(ann, first.ID, work.CategoryDone)
	left := w.get(ann, second.ID).Task.OpenWaits
	require.Len(t, left, 1)
	assert.Equal(t, work.WaitCondition, left[0].Kind)
	events := w.events(ann, second.ID, work.EventTaskWaitingChanged)
	assert.Equal(t, "cleared", events[0].Data["change"])
	assert.Equal(t, work.ActorSystem, events[0].Actor.Kind)
	assert.Equal(t, float64(first.Number), events[0].Data["on_task_number"])

	_, err = w.svc.AddWait(w.ctx, ann, work.AddWaitInput{TaskID: third.ID, Kind: work.WaitTask, OnTaskID: first.ID})
	assert.ErrorIs(t, err, work.ErrConflict, "nothing waits on a finished task")

	// Dropping finishes it too.
	w.move(ann, second.ID, work.CategoryDropped)
	assert.Empty(t, w.get(ann, third.ID).Task.OpenWaits)
}

func TestWaits_ATaskKeepsTheClaimItHadWhenItStartsWaiting(t *testing.T) {
	w := newWorld(t)
	task := w.task(ann, "one", work.CategoryReady)
	run := w.agent(alice, acme, "builder")
	held := w.claim(run, task.ID, work.RoleBuild).Claim
	wait := w.wait(run, work.AddWaitInput{TaskID: task.ID, Kind: work.WaitPerson, Note: "which region?"})
	assert.Len(t, w.get(ann, task.ID).Task.ActiveClaims, 1)
	got, err := w.svc.ClaimNext(w.ctx, w.agent(alice, acme, "other"), work.ClaimNextInput{Role: work.RoleShip})
	require.NoError(t, err)
	assert.Nil(t, got, "a waiting task is not claimable")

	_, err = w.svc.ClearWait(w.ctx, run, wait.ID)
	assert.ErrorIs(t, err, work.ErrPersonOnly, "an agent does not answer its own question")
	_, _, err = w.svc.AnswerWait(w.ctx, run, work.AnswerWaitInput{WaitID: wait.ID, Body: "eu"})
	assert.ErrorIs(t, err, work.ErrPersonOnly)
	cleared, comment, err := w.svc.AnswerWait(w.ctx, ben, work.AnswerWaitInput{WaitID: wait.ID, Body: "eu-west"})
	require.NoError(t, err)
	assert.Equal(t, bob, cleared.ClearedBy.UserID)
	assert.Equal(t, "eu-west", comment.Body)
	assert.Equal(t, []string{"eu-west"}, bodies(w.get(ann, task.ID).Comments))
	assert.Equal(t, "answered", w.events(ann, task.ID, work.EventTaskWaitingChanged)[0].Data["change"])
	w.finish(run, held, work.OutcomeDone, "")
}

func bodies(comments []work.Comment) []string {
	out := []string{}
	for _, c := range comments {
		out = append(out, c.Body)
	}
	return out
}

func TestWaits_AnAttemptsWaitAsksSomeoneWhoIsStillHere(t *testing.T) {
	w := newWorld(t)
	w.cp.members["erin"] = []string{acme}
	w.cp.members["frank"] = []string{acme}
	goal, err := w.svc.CreateGoal(w.ctx, ann, work.CreateGoalInput{Title: "owned", OwnerUserID: "frank"})
	require.NoError(t, err)
	// assignee erin, goal owner frank, creator bob, then nobody.
	blocked := func(title string) string {
		task := w.task(ben, title, work.CategoryReady, func(in *work.CreateTaskInput) {
			in.GoalID, in.Assignee = goal.ID, &work.Assignee{Kind: work.AssigneePerson, ID: "erin"}
		})
		for range work.MaxFailedAttempts {
			w.fail(task.ID, work.RoleBuild, "no")
		}
		return task.ID
	}
	asked := func(taskID string) string {
		waits := w.get(ann, taskID).Task.OpenWaits
		require.Len(t, waits, 1)
		return waits[0].OnUserID
	}
	first := blocked("first")
	assert.Equal(t, "erin", asked(first))
	mine := func(a work.Actor, scope work.WaitScope) []string {
		page, err := w.svc.ListWaits(w.ctx, a, work.ListWaitsInput{Scope: scope})
		require.NoError(t, err)
		var out []string
		for _, wait := range page.Waits {
			out = append(out, wait.Task.Title)
		}
		return out
	}
	assert.Empty(t, mine(ann, work.WaitsMine))
	assert.Equal(t, []string{"first"}, mine(ann, work.WaitsOthers))

	// erin leaves: her wait asks any member, so it is in everyone's list.
	w.cp.leaves("erin")
	assert.Equal(t, "", asked(first))
	assert.Equal(t, []string{"first"}, mine(ann, work.WaitsMine))
	assert.Empty(t, mine(ann, work.WaitsOthers))
	page, err := w.svc.ListTasks(w.ctx, ann, work.ListTasksInput{Filter: work.TaskFilter{WaitingOnUserID: alice}})
	require.NoError(t, err)
	assert.Equal(t, []string{"first"}, titles(page.Tasks))

	w.cp.members["erin"] = []string{acme}
	task := w.task(ben, "for the owner", work.CategoryReady, func(in *work.CreateTaskInput) { in.GoalID = goal.ID })
	for range work.MaxFailedAttempts {
		w.fail(task.ID, work.RoleBuild, "no")
	}
	assert.Equal(t, "frank", asked(task.ID))
	w.cp.leaves("frank")
	task = w.task(ben, "for the creator", work.CategoryReady, func(in *work.CreateTaskInput) { in.GoalID = goal.ID })
	for range work.MaxFailedAttempts {
		w.fail(task.ID, work.RoleBuild, "no")
	}
	assert.Equal(t, bob, asked(task.ID))
	run := w.agent(alice, acme, "planner")
	proposal, err := w.svc.CreateTask(w.ctx, run, work.CreateTaskInput{Title: "for anyone"})
	require.NoError(t, err)
	w.move(ann, proposal.ID, work.CategoryReady)
	for range work.MaxFailedAttempts {
		w.fail(proposal.ID, work.RoleBuild, "no")
	}
	assert.Equal(t, "", asked(proposal.ID))
	assert.Contains(t, mine(ann, work.WaitsMine), "for anyone")
	assert.Contains(t, mine(ben, work.WaitsMine), "for anyone")

	// A person cannot be asked who is not here.
	_, err = w.svc.AddWait(w.ctx, ann, work.AddWaitInput{TaskID: task.ID, Kind: work.WaitPerson, OnUserID: "frank"})
	assert.ErrorIs(t, err, work.ErrInvalidArgument)
}

func TestWaits_TakeOverIsOneTransaction(t *testing.T) {
	w := newWorld(t)
	task := w.task(ann, "stuck", work.CategoryReady)
	for range work.MaxFailedAttempts {
		w.fail(task.ID, work.RoleBuild, "no")
	}
	attempts := w.get(ann, task.ID).Task.OpenWaits[0]
	condition := w.wait(ann, work.AddWaitInput{TaskID: task.ID, Kind: work.WaitCondition, Note: "the cert"})

	_, err := w.svc.TakeOverWait(w.ctx, w.agent(alice, acme, "eager"), attempts.ID)
	assert.ErrorIs(t, err, work.ErrPersonOnly)
	_, err = w.svc.TakeOverWait(w.ctx, ben, condition.ID)
	assert.Error(t, err, "only a blocked role is taken over")
	_, err = w.svc.TakeOverWait(w.ctx, ben, attempts.ID)
	require.ErrorIs(t, err, work.ErrWaiting)
	held := w.get(ann, task.ID).Task
	assert.Len(t, held.OpenWaits, 2, "nothing of the refused take over stayed")
	assert.Nil(t, held.Assignee)

	_, err = w.svc.ClearWait(w.ctx, ann, condition.ID)
	require.NoError(t, err)
	got, err := w.svc.TakeOverWait(w.ctx, ben, attempts.ID)
	require.NoError(t, err)
	assert.Equal(t, work.HolderPerson, got.Claim.HolderKind)
	assert.Equal(t, work.RoleBuild, got.Claim.Role)
	assert.Equal(t, &work.Assignee{Kind: work.AssigneePerson, ID: bob}, got.Task.Assignee)
	assert.Empty(t, got.Task.OpenWaits)
}

func TestEvents_AreTheTasksHistory(t *testing.T) {
	w := newWorld(t)
	run := w.agent(alice, acme, "planner")
	task, err := w.svc.CreateTask(w.ctx, run, work.CreateTaskInput{Title: "a secret title", Description: "secret words"})
	require.NoError(t, err)
	w.move(ann, task.ID, work.CategoryReady)
	_, err = w.svc.AddComment(w.ctx, ann, work.AddCommentInput{TaskID: task.ID, Body: "secret comment"})
	require.NoError(t, err)
	link, err := w.svc.AddLink(w.ctx, ann, work.AddLinkInput{TaskID: task.ID, Kind: work.LinkPullRequest, Ref: "acme/app#1"})
	require.NoError(t, err)
	same, err := w.svc.AddLink(w.ctx, ben, work.AddLinkInput{TaskID: task.ID, Kind: work.LinkPullRequest, Ref: "acme/app#1", Title: "again"})
	require.NoError(t, err)
	assert.Equal(t, link.ID, same.ID)
	require.NoError(t, w.svc.RemoveLink(w.ctx, ann, link.ID))
	claim := w.claim(run, task.ID, work.RoleBuild).Claim
	w.finish(run, claim, work.OutcomeFailed, "tests fail")

	got, err := w.svc.ListEvents(w.ctx, ann, work.ListEventsInput{TaskID: task.ID})
	require.NoError(t, err)
	types := make([]work.EventType, len(got.Events))
	for i, e := range got.Events {
		types[i] = e.Type
		assert.Equal(t, task.ID, e.TaskID)
		assert.NotContains(t, encoded(t, e.Data), "secret")
		assert.NotContains(t, encoded(t, e), run.RunID)
	}
	assert.Equal(t, []work.EventType{
		work.EventTaskClaimFailed, work.EventTaskClaimed, work.EventTaskUnlinked, work.EventTaskLinked,
		work.EventTaskCommented, work.EventTaskLaneChanged, work.EventTaskCreated,
	}, types, "newest first")
	created := got.Events[len(got.Events)-1]
	assert.Equal(t, true, created.Data["via_chat"])
	assert.Equal(t, "triage", created.Data["category"])
	assert.Equal(t, work.Author{Kind: work.ActorAgent, UserID: alice, WorkflowName: "planner"}, created.Actor)
	failed := got.Events[0]
	assert.Equal(t, map[string]any{"role": "build", "holder_kind": "run", "outcome": "failed", "reason": "tests fail"}, failed.Data)

	paged, err := w.svc.ListEvents(w.ctx, ann, work.ListEventsInput{TaskID: task.ID, Page: work.PageInput{PageSize: 5}})
	require.NoError(t, err)
	assert.Len(t, paged.Events, 5)
	assert.Equal(t, int32(7), paged.TotalCount)
	rest, err := w.svc.ListEvents(w.ctx, ann, work.ListEventsInput{TaskID: task.ID, Page: work.PageInput{PageSize: 5, PageToken: paged.NextPageToken}})
	require.NoError(t, err)
	assert.Len(t, rest.Events, 2)
	assert.Empty(t, rest.NextPageToken)
}

func TestTask_FilterByProjectsCountsEachTaskOnce(t *testing.T) {
	w := newWorld(t)
	web, api, other := w.project(alice, acme), w.project(alice, acme), w.project(alice, acme)
	theirs := w.project(bob, acme)
	of := func(projects ...string) func(*work.CreateTaskInput) {
		return func(in *work.CreateTaskInput) { in.ProjectIDs = projects }
	}
	w.task(ann, "both", work.CategoryReady, of(web, api))
	w.task(ann, "web", work.CategoryReady, of(web))
	w.task(ann, "api and other", work.CategoryReady, of(api, other))
	w.task(ann, "elsewhere", work.CategoryReady, of(other))
	w.task(ann, "none", work.CategoryReady)

	filter := work.TaskFilter{ProjectIDs: []string{web, api, web}}
	var seen []string
	for token := ""; ; {
		page, err := w.svc.ListTasks(w.ctx, ann, work.ListTasksInput{Filter: filter, Page: work.PageInput{PageSize: 2, PageToken: token}})
		require.NoError(t, err)
		assert.Equal(t, int32(3), page.TotalCount)
		seen = append(seen, titles(page.Tasks)...)
		if token = page.NextPageToken; token == "" {
			break
		}
	}
	assert.Equal(t, []string{"both", "web", "api and other"}, seen, "claim order, each once")

	// One the caller cannot read refuses the filter rather than being dropped.
	mixed := work.TaskFilter{ProjectIDs: []string{web, theirs}}
	_, err := w.svc.ListTasks(w.ctx, ann, work.ListTasksInput{Filter: mixed})
	assert.ErrorIs(t, err, work.ErrNotFound)
	run := w.agent(alice, acme, "builder")
	_, err = w.svc.ClaimNext(w.ctx, run, work.ClaimNextInput{Role: work.RoleBuild, Filter: mixed})
	assert.ErrorIs(t, err, work.ErrNotFound)
	many := make([]string, 51)
	for i := range many {
		many[i] = strconv.Itoa(i)
	}
	_, err = w.svc.ListTasks(w.ctx, ann, work.ListTasksInput{Filter: work.TaskFilter{ProjectIDs: many}})
	assert.ErrorIs(t, err, work.ErrInvalidArgument)

	var claimed []string
	for {
		got, err := w.svc.ClaimNext(w.ctx, run, work.ClaimNextInput{Role: work.RoleBuild, Filter: filter})
		require.NoError(t, err)
		if got == nil {
			break
		}
		claimed = append(claimed, got.Task.Title)
	}
	assert.Equal(t, []string{"both", "web", "api and other"}, claimed)
}

// A write inside a request whose credential may not act in the org is refused
// by the same gate as a read.
func TestTask_ACredentialBoundToAnotherOrgIsRefused(t *testing.T) {
	w := newWorld(t)
	bound := authz.WithCredentialOrg(context.Background(), globex)
	bound = authz.WithMembership(bound, w.cp)
	_, err := w.svc.CreateTask(bound, ann, work.CreateTaskInput{Title: "x"})
	assert.ErrorIs(t, err, work.ErrNotFound)
}
