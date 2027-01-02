// Copyright (c) 2026 Reliant Labs

package work_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/work"
)

// board is one org's rows of every kind.
type board struct {
	lane  work.Lane
	tag   work.Tag
	goal  work.Goal
	task  work.Task
	wait  work.Wait
	claim work.Claim
	link  work.Link
}

func (w *world) board(a work.Actor) board {
	w.t.Helper()
	var b board
	var err error
	b.lane, err = w.svc.CreateLane(w.ctx, a, work.CreateLaneInput{Name: "Blocked upstream", Category: work.CategoryInProgress})
	require.NoError(w.t, err)
	b.tag, err = w.svc.CreateTag(w.ctx, a, work.CreateTagInput{Name: "billing"})
	require.NoError(w.t, err)
	b.goal, err = w.svc.CreateGoal(w.ctx, a, work.CreateGoalInput{Title: "Acme's secret goal"})
	require.NoError(w.t, err)
	b.task = w.task(a, "Acme's secret task", work.CategoryReady, func(in *work.CreateTaskInput) {
		in.GoalID, in.TagIDs = b.goal.ID, []string{b.tag.ID}
	})
	b.claim = w.claim(a, b.task.ID, work.RoleBuild).Claim
	b.wait = w.wait(a, work.AddWaitInput{TaskID: b.task.ID, Kind: work.WaitPerson, OnUserID: a.UserID, Note: "a question"})
	_, err = w.svc.AddComment(w.ctx, a, work.AddCommentInput{TaskID: b.task.ID, Body: "a secret comment"})
	require.NoError(w.t, err)
	b.link, err = w.svc.AddLink(w.ctx, a, work.AddLinkInput{TaskID: b.task.ID, Kind: work.LinkURL, Ref: "https://example.com/secret"})
	require.NoError(w.t, err)
	return b
}

// calls is every method that takes an actor, each aimed at b's rows.
func calls(svc work.Service, b board) map[string]func(context.Context, work.Actor) error {
	ref := work.ClaimRef{ClaimID: b.claim.ID, Fence: b.claim.Fence}
	return map[string]func(context.Context, work.Actor) error{
		"ListLanes": func(ctx context.Context, a work.Actor) error { _, err := svc.ListLanes(ctx, a); return err },
		"CreateLane": func(ctx context.Context, a work.Actor) error {
			_, err := svc.CreateLane(ctx, a, work.CreateLaneInput{Name: "New", Category: work.CategoryReady})
			return err
		},
		"UpdateLane": func(ctx context.Context, a work.Actor) error {
			_, err := svc.UpdateLane(ctx, a, work.UpdateLaneInput{LaneID: b.lane.ID, Name: ptr("Taken")})
			return err
		},
		"ReorderLanes": func(ctx context.Context, a work.Actor) error {
			_, err := svc.ReorderLanes(ctx, a, []string{b.lane.ID})
			return err
		},
		"DeleteLane": func(ctx context.Context, a work.Actor) error {
			return svc.DeleteLane(ctx, a, work.DeleteLaneInput{LaneID: b.lane.ID})
		},
		"ListTags": func(ctx context.Context, a work.Actor) error { _, err := svc.ListTags(ctx, a); return err },
		"CreateTag": func(ctx context.Context, a work.Actor) error {
			_, err := svc.CreateTag(ctx, a, work.CreateTagInput{Name: "child", ParentTagID: b.tag.ID})
			return err
		},
		"UpdateTag": func(ctx context.Context, a work.Actor) error {
			_, err := svc.UpdateTag(ctx, a, work.UpdateTagInput{TagID: b.tag.ID, Name: ptr("taken")})
			return err
		},
		"DeleteTag": func(ctx context.Context, a work.Actor) error { return svc.DeleteTag(ctx, a, b.tag.ID) },
		"ListGoals": func(ctx context.Context, a work.Actor) error {
			_, err := svc.ListGoals(ctx, a, work.ListGoalsInput{TagID: b.tag.ID})
			return err
		},
		"GetGoal": func(ctx context.Context, a work.Actor) error { _, err := svc.GetGoal(ctx, a, b.goal.ID); return err },
		"CreateGoal": func(ctx context.Context, a work.Actor) error {
			_, err := svc.CreateGoal(ctx, a, work.CreateGoalInput{Title: "child", ParentGoalID: b.goal.ID})
			return err
		},
		"UpdateGoal": func(ctx context.Context, a work.Actor) error {
			_, err := svc.UpdateGoal(ctx, a, work.UpdateGoalInput{GoalID: b.goal.ID, ExpectedVersion: b.goal.Version, Title: ptr("taken")})
			return err
		},
		"ListTasks": func(ctx context.Context, a work.Actor) error {
			_, err := svc.ListTasks(ctx, a, work.ListTasksInput{Filter: work.TaskFilter{GoalID: b.goal.ID}})
			return err
		},
		"GetTask": func(ctx context.Context, a work.Actor) error {
			_, err := svc.GetTask(ctx, a, work.GetTaskInput{TaskID: b.task.ID})
			return err
		},
		"CreateTask": func(ctx context.Context, a work.Actor) error {
			_, err := svc.CreateTask(ctx, a, work.CreateTaskInput{Title: "in their goal", GoalID: b.goal.ID})
			return err
		},
		"UpdateTask": func(ctx context.Context, a work.Actor) error {
			_, err := svc.UpdateTask(ctx, a, work.UpdateTaskInput{TaskID: b.task.ID, ExpectedVersion: b.task.Version, Title: ptr("taken")})
			return err
		},
		"MoveTask": func(ctx context.Context, a work.Actor) error {
			_, err := svc.MoveTask(ctx, a, work.MoveTaskInput{TaskID: b.task.ID, ExpectedVersion: b.task.Version, LaneID: b.lane.ID})
			return err
		},
		"ListWaits": func(ctx context.Context, a work.Actor) error {
			got, err := svc.ListWaits(ctx, a, work.ListWaitsInput{Scope: work.WaitsAll})
			if err == nil && len(got.Waits) > 0 && a.OrgID == globex {
				return errors.New("another org's waits were listed")
			}
			return err
		},
		"AddWait": func(ctx context.Context, a work.Actor) error {
			_, err := svc.AddWait(ctx, a, work.AddWaitInput{TaskID: b.task.ID, Kind: work.WaitCondition, Note: "x"})
			return err
		},
		"ClearWait": func(ctx context.Context, a work.Actor) error { _, err := svc.ClearWait(ctx, a, b.wait.ID); return err },
		"AnswerWait": func(ctx context.Context, a work.Actor) error {
			_, _, err := svc.AnswerWait(ctx, a, work.AnswerWaitInput{WaitID: b.wait.ID, Body: "yes"})
			return err
		},
		"TakeOverWait": func(ctx context.Context, a work.Actor) error {
			_, err := svc.TakeOverWait(ctx, a, b.wait.ID)
			return err
		},
		"ListClaims": func(ctx context.Context, a work.Actor) error {
			_, err := svc.ListClaims(ctx, a, work.ListClaimsInput{TaskID: b.task.ID})
			return err
		},
		"Claim": func(ctx context.Context, a work.Actor) error {
			_, err := svc.Claim(ctx, a, work.ClaimInput{TaskID: b.task.ID, Role: work.RoleShip})
			return err
		},
		"ClaimNext": func(ctx context.Context, a work.Actor) error {
			got, err := svc.ClaimNext(ctx, a, work.ClaimNextInput{Role: work.RoleShip})
			if err == nil && got != nil && a.OrgID == globex {
				return errors.New("another org's task was claimed")
			}
			return err
		},
		"RenewClaim": func(ctx context.Context, a work.Actor) error { _, err := svc.RenewClaim(ctx, a, ref); return err },
		"FinishClaim": func(ctx context.Context, a work.Actor) error {
			_, err := svc.FinishClaim(ctx, a, work.FinishClaimInput{ClaimRef: ref, Outcome: work.OutcomeReleased})
			return err
		},
		"AddComment": func(ctx context.Context, a work.Actor) error {
			_, err := svc.AddComment(ctx, a, work.AddCommentInput{TaskID: b.task.ID, Body: "hi"})
			return err
		},
		"ListComments": func(ctx context.Context, a work.Actor) error {
			_, err := svc.ListComments(ctx, a, work.ListCommentsInput{GoalID: b.goal.ID})
			return err
		},
		"AddLink": func(ctx context.Context, a work.Actor) error {
			_, err := svc.AddLink(ctx, a, work.AddLinkInput{GoalID: b.goal.ID, Kind: work.LinkURL, Ref: "https://example.com"})
			return err
		},
		"RemoveLink": func(ctx context.Context, a work.Actor) error { return svc.RemoveLink(ctx, a, b.link.ID) },
		"ListEvents": func(ctx context.Context, a work.Actor) error {
			_, err := svc.ListEvents(ctx, a, work.ListEventsInput{TaskID: b.task.ID})
			return err
		},
	}
}

// Methods that name no row, so another org's caller simply sees their own.
var ownOrgOnly = []string{"ListLanes", "CreateLane", "ListTags", "ListWaits", "ClaimNext"}

func TestWork_EveryMethodIsListed(t *testing.T) {
	listed := calls(nil, board{})
	iface := reflect.TypeOf((*work.Service)(nil)).Elem()
	// Without an actor: GetAccess answers rather than refuses, and the last
	// two are Reliant's own claim sweep.
	skip := map[string]bool{"GetAccess": true, "ListRunClaims": true, "SweepClaim": true}
	for i := range iface.NumMethod() {
		name := iface.Method(i).Name
		if !skip[name] {
			assert.Contains(t, listed, name, "add %s to calls, so the gate and org tests cover it", name)
		}
	}
}

func TestWork_AnotherOrgIsNotFound(t *testing.T) {
	w := newWorld(t)
	b := w.board(ann)
	w.lanes(cat)
	before := encoded(t, w.get(ann, b.task.ID))

	// carol in her own org, naming acme's rows; and carol naming acme, which
	// she is not a member of.
	for name, call := range calls(w.svc, b) {
		err := call(w.ctx, cat)
		switch {
		case name == "ReorderLanes":
			assert.ErrorIs(t, err, work.ErrInvalidArgument, name)
		case slices.Contains(ownOrgOnly, name):
			assert.NoError(t, err, name)
		default:
			assert.ErrorIs(t, err, work.ErrNotFound, name)
		}
		assert.ErrorIs(t, call(w.ctx, person(carol, acme)), work.ErrNotFound, name+" outside the org")
	}

	assert.JSONEq(t, before, encoded(t, w.get(ann, b.task.ID)), "nothing of acme's changed")
	for _, listed := range []any{
		must(w.svc.ListTasks(w.ctx, cat, work.ListTasksInput{})),
		must(w.svc.ListGoals(w.ctx, cat, work.ListGoalsInput{IncludeClosed: true})),
		must(w.svc.ListTags(w.ctx, cat)),
		must(w.svc.ListClaims(w.ctx, cat, work.ListClaimsInput{})),
		must(w.svc.ListEvents(w.ctx, cat, work.ListEventsInput{})),
		must(w.svc.ListWaits(w.ctx, cat, work.ListWaitsInput{Scope: work.WaitsMine})),
	} {
		assert.NotContains(t, encoded(t, listed), "secret")
		assert.NotContains(t, encoded(t, listed), b.task.ID)
	}

	// A move's target and neighbour, and a wait's task, must be the org's too.
	theirs := w.task(cat, "carol's own", work.CategoryReady)
	_, err := w.svc.MoveTask(w.ctx, cat, work.MoveTaskInput{TaskID: theirs.ID, ExpectedVersion: theirs.Version, LaneID: b.lane.ID})
	assert.ErrorIs(t, err, work.ErrNotFound)
	_, err = w.svc.MoveTask(w.ctx, cat, work.MoveTaskInput{
		TaskID: theirs.ID, ExpectedVersion: theirs.Version, LaneID: theirs.LaneID, BeforeTaskID: b.task.ID,
	})
	assert.ErrorIs(t, err, work.ErrNotFound)
	_, err = w.svc.AddWait(w.ctx, cat, work.AddWaitInput{TaskID: theirs.ID, Kind: work.WaitTask, OnTaskID: b.task.ID})
	assert.ErrorIs(t, err, work.ErrNotFound)
	_, err = w.svc.AddLink(w.ctx, cat, work.AddLinkInput{TaskID: theirs.ID, Kind: work.LinkTask, Ref: b.task.ID})
	assert.ErrorIs(t, err, work.ErrNotFound)

	// Numbers count per org.
	assert.Equal(t, int64(1), theirs.Number)
	assert.Equal(t, int64(1), b.task.Number)
}

func TestWork_TheGateRefusesEveryMethod(t *testing.T) {
	w := newWorld(t)
	b := w.board(ann)

	refused := map[string]work.Actor{
		"an org without the entitlement": person(dave, initech),
		"no user":                        {OrgID: acme, Kind: work.ActorPerson},
		"no org":                         {UserID: alice, Kind: work.ActorPerson},
		"the system actor over a method": {UserID: alice, OrgID: acme, Kind: work.ActorSystem},
	}
	for name, call := range calls(w.svc, b) {
		for why, actor := range refused {
			assert.ErrorIs(t, call(w.ctx, actor), work.ErrNotFound, "%s: %s", name, why)
		}
		// An app's end-user session is the app to the gate, and nobody here.
		assert.ErrorIs(t, call(authz.WithEndUser(w.ctx, "end-user"), ann), work.ErrNotFound, "%s: an end user", name)
		assert.ErrorIs(t, call(authz.WithRunEndUser(w.ctx, "end-user"), ann), work.ErrNotFound, "%s: an end user's run", name)
	}
	for _, c := range []struct {
		actor work.Actor
		want  bool
	}{{ann, true}, {person(dave, initech), false}, {person(carol, acme), false}} {
		got, err := w.svc.GetAccess(w.ctx, c.actor)
		require.NoError(t, err)
		assert.Equal(t, c.want, got, c.actor.UserID)
	}

	// An outage is a refusal too.
	w.cp.mu.Lock()
	w.cp.down = errors.New("control plane unreachable")
	w.cp.mu.Unlock()
	_, err := w.svc.ListTasks(w.ctx, ann, work.ListTasksInput{})
	assert.ErrorIs(t, err, work.ErrNotFound)
}

func TestWork_ALinkNeverWidensAccess(t *testing.T) {
	w := newWorld(t)
	// alice's private chat, its run and her private project.
	run := w.agent(alice, acme, "builder")
	project := w.project(alice, acme)
	task := w.task(ann, "Ship it", work.CategoryReady, func(in *work.CreateTaskInput) { in.ProjectIDs = []string{project} })
	for _, in := range []work.AddLinkInput{
		{TaskID: task.ID, Kind: work.LinkChat, Ref: run.ChatID, Title: "the secret chat", URL: "https://example.com/secret-chat"},
		{TaskID: task.ID, Kind: work.LinkRun, Ref: run.RunID, Title: "the secret run"},
		{TaskID: task.ID, Kind: work.LinkPullRequest, Ref: "acme/app#7", URL: "https://github.com/acme/app/pull/7"},
	} {
		_, err := w.svc.AddLink(w.ctx, ann, in)
		require.NoError(t, err)
	}
	claim := w.claim(run, task.ID, work.RoleBuild).Claim
	_, err := w.svc.AddComment(w.ctx, run, work.AddCommentInput{TaskID: task.ID, Body: "done, mostly"})
	require.NoError(t, err)
	wait := w.wait(run, work.AddWaitInput{TaskID: task.ID, Kind: work.WaitPerson, Note: "which region?"})

	seen := w.get(ann, task.ID)
	assert.Equal(t, run.ChatID, seen.Task.ActiveClaims[0].ChatID)
	assert.Equal(t, "builder", seen.Task.ActiveClaims[0].WorkflowName)
	assert.Equal(t, "builder", seen.Task.OpenWaits[0].CreatedBy.WorkflowName)
	assert.Equal(t, []work.ProjectRef{{ID: project}}, seen.Task.Projects)
	require.Len(t, seen.Links, 3)
	assert.Equal(t, "the secret chat", seen.Links[0].Title)
	assert.Equal(t, work.LinkStatusUnknown, seen.Links[2].Status, "no GitHub access of her own")

	detail := w.get(ben, task.ID)
	require.Len(t, detail.Links, 3)
	for _, l := range detail.Links[:2] {
		assert.Equal(t, work.Link{ID: l.ID, TaskID: task.ID, Kind: l.Kind, Private: true}, l, "only the kind and that it is private")
	}
	assert.Equal(t, "acme/app#7", detail.Links[2].Ref)
	held := detail.Task.ActiveClaims[0]
	assert.True(t, held.Private)
	assert.Empty(t, held.RunID)
	assert.Empty(t, held.ChatID)
	assert.Equal(t, "builder", held.WorkflowName, "who holds it is the org's to see")
	assert.Equal(t, []work.ProjectRef{{Private: true}}, detail.Task.Projects)

	// Nothing bob can read names alice's chat or run.
	for name, v := range map[string]any{
		"task":     detail,
		"tasks":    must(w.svc.ListTasks(w.ctx, ben, work.ListTasksInput{})),
		"waits":    must(w.svc.ListWaits(w.ctx, ben, work.ListWaitsInput{})),
		"claims":   must(w.svc.ListClaims(w.ctx, ben, work.ListClaimsInput{})),
		"comments": must(w.svc.ListComments(w.ctx, ben, work.ListCommentsInput{TaskID: task.ID})),
		"events":   must(w.svc.ListEvents(w.ctx, ben, work.ListEventsInput{})),
		"cleared":  must(w.svc.ClearWait(w.ctx, ben, wait.ID)),
		"released": must(w.svc.FinishClaim(w.ctx, ben, work.FinishClaimInput{
			ClaimRef: work.ClaimRef{ClaimID: claim.ID}, Outcome: work.OutcomeReleased,
		})),
	} {
		assert.NotContains(t, encoded(t, v), run.ChatID, name)
		assert.NotContains(t, encoded(t, v), "secret", name)
	}

	// Nor may he point at what he cannot read, or learn of it by filtering.
	for _, in := range []work.AddLinkInput{
		{TaskID: task.ID, Kind: work.LinkChat, Ref: run.ChatID},
		{TaskID: task.ID, Kind: work.LinkRun, Ref: run.RunID},
	} {
		_, err := w.svc.AddLink(w.ctx, ben, in)
		assert.ErrorIs(t, err, work.ErrNotFound)
	}
	_, err = w.svc.CreateTask(w.ctx, ben, work.CreateTaskInput{Title: "x", ProjectIDs: []string{project}})
	assert.ErrorIs(t, err, work.ErrNotFound)
	_, err = w.svc.ListTasks(w.ctx, ben, work.ListTasksInput{Filter: work.TaskFilter{ProjectIDs: []string{project}}})
	assert.ErrorIs(t, err, work.ErrNotFound)

	// Replacing a task's projects leaves those he cannot read.
	mine := w.project(bob, acme)
	_, err = w.svc.UpdateTask(w.ctx, ben, work.UpdateTaskInput{
		TaskID: task.ID, ExpectedVersion: w.get(ben, task.ID).Task.Version, ProjectIDs: &[]string{mine},
	})
	require.NoError(t, err)
	assert.ElementsMatch(t, []work.ProjectRef{{ID: project}, {Private: true}}, w.get(ann, task.ID).Task.Projects)
}

func TestWork_SharingShowsWhatAMemberMayRead(t *testing.T) {
	w := newWorld(t)
	shared, private := w.agent(alice, acme, "builder"), w.agent(alice, acme, "builder")
	project, unshared := w.project(alice, acme), w.project(alice, acme)
	goal, err := w.svc.CreateGoal(w.ctx, ann, work.CreateGoalInput{Title: "goal"})
	require.NoError(t, err)
	task := w.task(ann, "Ship it", work.CategoryReady, func(in *work.CreateTaskInput) {
		in.ProjectIDs, in.GoalID = []string{project, unshared}, goal.ID
	})
	// Everything that can carry a chat or run id: links of both kinds on the
	// task and its goal, claims, and what a run wrote.
	for _, run := range []work.Actor{shared, private} {
		for _, in := range []work.AddLinkInput{
			{TaskID: task.ID, Kind: work.LinkChat, Ref: run.ChatID},
			{TaskID: task.ID, Kind: work.LinkRun, Ref: run.RunID},
			{GoalID: goal.ID, Kind: work.LinkChat, Ref: run.ChatID},
		} {
			_, err := w.svc.AddLink(w.ctx, run, in)
			require.NoError(t, err)
		}
		_, err := w.svc.AddComment(w.ctx, run, work.AddCommentInput{TaskID: task.ID, Body: "progress"})
		require.NoError(t, err)
	}
	w.claim(shared, task.ID, work.RoleBuild)
	w.claim(private, task.ID, work.RoleShip)
	w.wait(private, work.AddWaitInput{TaskID: task.ID, Kind: work.WaitPerson, Note: "which region?"})
	for _, share := range []struct{ table, id string }{{"chats", shared.ChatID}, {"projects", project}} {
		_, err := w.env.SQL.ExecContext(w.ctx, `UPDATE `+share.table+` SET visibility = 'org', shared_at = NOW() WHERE id = $1`, share.id)
		require.NoError(t, err)
	}

	// Every read that answers with any of it.
	reads := func(ctx context.Context) map[string]any {
		return map[string]any{
			"GetTask":      must(w.svc.GetTask(ctx, ben, work.GetTaskInput{TaskID: task.ID})),
			"ListTasks":    must(w.svc.ListTasks(ctx, ben, work.ListTasksInput{})),
			"ListWaits":    must(w.svc.ListWaits(ctx, ben, work.ListWaitsInput{})),
			"ListClaims":   must(w.svc.ListClaims(ctx, ben, work.ListClaimsInput{})),
			"ListComments": must(w.svc.ListComments(ctx, ben, work.ListCommentsInput{TaskID: task.ID})),
			"task events":  must(w.svc.ListEvents(ctx, ben, work.ListEventsInput{TaskID: task.ID})),
			"goal events":  must(w.svc.ListEvents(ctx, ben, work.ListEventsInput{GoalID: goal.ID})),
			"org events":   must(w.svc.ListEvents(ctx, ben, work.ListEventsInput{})),
			"GetGoal":      must(w.svc.GetGoal(ctx, ben, goal.ID)),
			"ListGoals":    must(w.svc.ListGoals(ctx, ben, work.ListGoalsInput{})),
		}
	}
	// A viewer is a person signed in; an agent's credential is not.
	member := reads(auth.WithCredential(w.ctx, auth.CredentialSession))
	agent := reads(auth.WithCredential(w.ctx, auth.CredentialAccessToken))
	for name := range member {
		for who, got := range map[string]any{"member": member[name], "agent": agent[name]} {
			assert.NotContains(t, encoded(t, got), private.ChatID, "%s to the %s", name, who)
			assert.NotContains(t, encoded(t, got), unshared, "%s to the %s", name, who)
		}
		assert.NotContains(t, encoded(t, agent[name]), shared.ChatID, "%s to the agent", name)
		assert.NotContains(t, encoded(t, agent[name]), project, "%s to the agent", name)
	}
	// What was shared, the member does see, so the absences above mean something.
	for _, name := range []string{"GetTask", "ListTasks", "ListClaims"} {
		assert.Contains(t, encoded(t, member[name]), shared.ChatID, name)
	}
	assert.Contains(t, encoded(t, member["GetGoal"]), shared.ChatID)
	got := member["GetTask"].(work.TaskDetail)
	assert.ElementsMatch(t, []work.ProjectRef{{ID: project}, {Private: true}}, got.Task.Projects)
	require.Len(t, got.Links, 4)
	for _, l := range got.Links {
		assert.Equal(t, l.Private, l.Ref == "", "%+v", l)
	}
}

// Being named on a project (project_members) reads the project, and gives the
// board nothing: a task may not be linked to it, which a read is all it takes
// to do for a project shared with the org.
func TestWork_ANameOnAProjectLinksNothing(t *testing.T) {
	w := newWorld(t)
	project := w.project(alice, acme)
	_, err := w.env.SQL.ExecContext(w.ctx, `INSERT INTO project_members (project_id, user_id, granted_by) VALUES ($1, $2, $3)`, project, bob, alice)
	require.NoError(t, err)
	member := authz.WithGrants(auth.WithCredential(w.ctx, auth.CredentialSession), store.NewGrants(w.env.ORM))
	_, err = w.svc.CreateTask(member, ben, work.CreateTaskInput{Title: "Ship it", ProjectIDs: []string{project}})
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), "%v", err)

	_, err = w.env.SQL.ExecContext(w.ctx, `UPDATE projects SET visibility = 'org', shared_at = NOW() WHERE id = $1`, project)
	require.NoError(t, err)
	_, err = w.svc.CreateTask(member, ben, work.CreateTaskInput{Title: "Ship it", ProjectIDs: []string{project}})
	require.NoError(t, err, "a project shared with the org may be linked, as before")
}

// project is a private project of userID's in orgID.
func (w *world) project(userID, orgID string) string {
	w.t.Helper()
	id := "project-" + uuid.NewString()
	now := w.clock.Now()
	require.NoError(w.t, store.CreateProject(w.ctx, w.env.ORM, &store.Project{
		ID: id, Name: id, Path: "/tmp/" + id, UserID: userID, OrgID: &orgID, Tags: []string{}, IsGitRepo: ptr(true),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	return id
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
