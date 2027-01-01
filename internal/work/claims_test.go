// Copyright (c) 2026 Reliant Labs

package work_test

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/work"
)

func TestClaimNext_ConcurrentClaimersNeverShareATask(t *testing.T) {
	w := newWorld(t)
	const tasks, runs = 8, 12
	for i := range tasks {
		w.task(ann, "task "+strconv.Itoa(i), work.CategoryReady)
	}
	agents := make([]work.Actor, runs)
	for i := range agents {
		agents[i] = w.agent(alice, acme, "builder")
	}

	var mu sync.Mutex
	got := map[string]int{}
	var none int
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, a := range agents {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			res, err := w.svc.ClaimNext(w.ctx, a, work.ClaimNextInput{Role: work.RoleBuild})
			mu.Lock()
			defer mu.Unlock()
			if !assert.NoError(t, err) {
				return
			}
			if res == nil {
				none++
				return
			}
			got[res.Task.ID]++
		}()
	}
	close(start)
	wg.Wait()

	for id, n := range got {
		assert.Equal(t, 1, n, "task %s was claimed by %d runs", id, n)
	}
	assert.Len(t, got, tasks, "every task found a claimer")
	assert.Equal(t, runs-tasks, none)
}

func TestClaimNext_ConcurrentClaimsOfOneTaskHaveOneWinner(t *testing.T) {
	w := newWorld(t)
	task := w.task(ann, "one", work.CategoryReady)
	agents := make([]work.Actor, 6)
	for i := range agents {
		agents[i] = w.agent(alice, acme, "builder")
	}
	var wg sync.WaitGroup
	errs := make([]error, len(agents))
	start := make(chan struct{})
	for i, a := range agents {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, errs[i] = w.svc.Claim(w.ctx, a, work.ClaimInput{TaskID: task.ID, Role: work.RoleBuild})
		}()
	}
	close(start)
	wg.Wait()
	var won int
	for _, err := range errs {
		if err == nil {
			won++
			continue
		}
		assert.ErrorIs(t, err, work.ErrClaimed)
	}
	assert.Equal(t, 1, won)
	assert.Len(t, w.get(ann, task.ID).Task.ActiveClaims, 1)
}

func TestClaimNext_WorksInClaimOrder(t *testing.T) {
	w := newWorld(t)
	priority := func(p work.Priority) func(*work.CreateTaskInput) {
		return func(in *work.CreateTaskInput) { in.Priority = p }
	}
	none := w.task(ann, "none", work.CategoryReady)
	first := w.task(ann, "high, first", work.CategoryReady, priority(work.PriorityHigh))
	second := w.task(ann, "high, second", work.CategoryReady, priority(work.PriorityHigh))
	urgent := w.task(ann, "urgent", work.CategoryReady, priority(work.PriorityUrgent))
	w.task(ann, "not accepted", work.CategoryTriage, priority(work.PriorityUrgent))
	blocked := w.task(ann, "waiting", work.CategoryReady, priority(work.PriorityUrgent))
	w.wait(ann, work.AddWaitInput{TaskID: blocked.ID, Kind: work.WaitCondition, Note: "until the cert renews"})

	// Placing second before first changes only their order among equals.
	_, err := w.svc.MoveTask(w.ctx, ann, work.MoveTaskInput{
		TaskID: second.ID, ExpectedVersion: second.Version, LaneID: second.LaneID, BeforeTaskID: first.ID,
	})
	require.NoError(t, err)
	listed, err := w.svc.ListTasks(w.ctx, ann, work.ListTasksInput{Filter: work.TaskFilter{LaneIDs: []string{none.LaneID}}})
	require.NoError(t, err)
	assert.Equal(t, []string{"urgent", "waiting", "high, second", "high, first", "none"}, titles(listed.Tasks))

	run := w.agent(alice, acme, "builder")
	var order []string
	for {
		res, err := w.svc.ClaimNext(w.ctx, run, work.ClaimNextInput{Role: work.RoleBuild})
		require.NoError(t, err)
		if res == nil {
			break
		}
		order = append(order, res.Task.Title)
	}
	assert.Equal(t, []string{urgent.Title, second.Title, first.Title, none.Title}, order)
}

func titles(tasks []work.Task) []string {
	out := make([]string, len(tasks))
	for i, task := range tasks {
		out[i] = task.Title
	}
	return out
}

func TestMoveTask_PlacesBetweenNeighboursForever(t *testing.T) {
	w := newWorld(t)
	a := w.task(ann, "a", work.CategoryReady)
	w.task(ann, "b", work.CategoryReady)
	c := w.task(ann, "c", work.CategoryReady)
	d := w.task(ann, "d", work.CategoryReady)
	// Halving the same gap runs out of floats; the lane is renumbered.
	move := func(id, after string) {
		_, err := w.svc.MoveTask(w.ctx, ann, work.MoveTaskInput{
			TaskID: id, ExpectedVersion: w.get(ann, id).Task.Version, LaneID: a.LaneID, AfterTaskID: after,
		})
		require.NoError(t, err)
	}
	for range 40 {
		move(c.ID, a.ID)
		move(d.ID, a.ID)
	}
	listed, err := w.svc.ListTasks(w.ctx, ann, work.ListTasksInput{})
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "d", "c", "b"}, titles(listed.Tasks))
}

func TestClaim_AskingAgainReturnsTheSameClaim(t *testing.T) {
	w := newWorld(t)
	task := w.task(ann, "one", work.CategoryReady)
	run := w.agent(alice, acme, "builder")
	first := w.claim(run, task.ID, work.RoleBuild)
	assert.False(t, first.AlreadyHeld)
	assert.Equal(t, work.HolderRun, first.Claim.HolderKind)
	require.NotNil(t, first.Claim.LeaseUntil)

	// A new wait does not take a claim away, only stops new ones.
	w.wait(run, work.AddWaitInput{TaskID: task.ID, Kind: work.WaitCondition, Note: "until CI is green"})
	again := w.claim(run, task.ID, work.RoleBuild)
	assert.True(t, again.AlreadyHeld)
	assert.Equal(t, first.Claim.ID, again.Claim.ID)
	assert.Equal(t, first.Claim.Fence, again.Claim.Fence)
	assert.True(t, again.Claim.LeaseUntil.After(*first.Claim.LeaseUntil), "asking again renews")
	_, err := w.svc.Claim(w.ctx, run, work.ClaimInput{TaskID: task.ID, Role: work.RoleShip})
	assert.ErrorIs(t, err, work.ErrWaiting)
	_, err = w.svc.RenewClaim(w.ctx, run, work.ClaimRef{ClaimID: first.Claim.ID, Fence: first.Claim.Fence})
	require.NoError(t, err)

	// A person holds a claim with no expiry; an agent outside a run holds none.
	held := w.claim(ann, w.task(ann, "two", work.CategoryReady).ID, work.RoleBuild).Claim
	assert.Equal(t, work.HolderPerson, held.HolderKind)
	assert.Nil(t, held.LeaseUntil)
	_, err = w.svc.Claim(w.ctx, work.Actor{UserID: alice, OrgID: acme, Kind: work.ActorAgent}, work.ClaimInput{TaskID: task.ID, Role: work.RoleBuild})
	assert.ErrorIs(t, err, work.ErrPersonOnly)
	_, err = w.svc.Claim(w.ctx, run, work.ClaimInput{TaskID: task.ID, Role: "Not A Slug"})
	assert.ErrorIs(t, err, work.ErrInvalidArgument)
}

func TestClaim_AStaleFenceIsRefused(t *testing.T) {
	w := newWorld(t)
	task := w.task(ann, "one", work.CategoryReady)
	slow := w.agent(alice, acme, "slow-builder")
	old := w.claim(slow, task.ID, work.RoleBuild).Claim
	ref := work.ClaimRef{ClaimID: old.ID, Fence: old.Fence}

	// A fence that is not the claim's, while the claim is still the run's.
	_, err := w.svc.RenewClaim(w.ctx, slow, work.ClaimRef{ClaimID: old.ID, Fence: old.Fence + 7})
	var stale *work.StaleClaimError
	require.ErrorAs(t, err, &stale)
	assert.Equal(t, work.ClaimActive, stale.Ended)
	// Another run may not touch it at all.
	other := w.agent(alice, acme, "fast-builder")
	_, err = w.svc.RenewClaim(w.ctx, other, ref)
	assert.ErrorIs(t, err, work.ErrClaimed)

	// The lease runs out and another run takes the task.
	w.clock.advance(work.DefaultLease + time.Minute)
	taken := w.claim(other, task.ID, work.RoleBuild).Claim
	assert.Greater(t, taken.Fence, old.Fence)

	for name, call := range map[string]func() error{
		"renew": func() error { _, err := w.svc.RenewClaim(w.ctx, slow, ref); return err },
		"finish": func() error {
			_, err := w.svc.FinishClaim(w.ctx, slow, work.FinishClaimInput{ClaimRef: ref, Outcome: work.OutcomeDone})
			return err
		},
		"move with the fence": func() error {
			_, err := w.svc.MoveTask(w.ctx, slow, work.MoveTaskInput{
				TaskID: task.ID, ExpectedVersion: w.get(ann, task.ID).Task.Version,
				LaneID: w.lanes(ann)[work.CategoryReview].ID, Fence: old.Fence,
			})
			return err
		},
		"move without one": func() error {
			_, err := w.svc.MoveTask(w.ctx, slow, work.MoveTaskInput{
				TaskID: task.ID, ExpectedVersion: w.get(ann, task.ID).Task.Version, LaneID: w.lanes(ann)[work.CategoryReview].ID,
			})
			return err
		},
	} {
		err := call()
		require.ErrorIs(t, err, work.ErrStaleClaim, name)
		require.ErrorAs(t, err, &stale, name)
		assert.Equal(t, work.ClaimLapsed, stale.Ended, name)
		require.NotNil(t, stale.HeldBy, name)
		assert.Equal(t, "fast-builder", stale.HeldBy.WorkflowName, name)
		assert.NotContains(t, err.Error(), other.RunID, name)
	}
	assert.Equal(t, work.CategoryReady, w.get(ann, task.ID).Task.Category)

	// The holder, naming its fence, moves it.
	got, err := w.svc.MoveTask(w.ctx, other, work.MoveTaskInput{
		TaskID: task.ID, ExpectedVersion: w.get(ann, task.ID).Task.Version,
		LaneID: w.lanes(ann)[work.CategoryReview].ID, Fence: taken.Fence,
	})
	require.NoError(t, err)
	assert.Equal(t, work.CategoryReview, got.Category)
	// Having closed its own claim, it may still move the task on, and
	// finishing twice is the same answer.
	w.finish(other, taken, work.OutcomeDone, "")
	w.finish(other, taken, work.OutcomeDone, "")
	w.move(other, task.ID, work.CategoryShipping)
}

func TestClaim_ThreeFailuresBlockTheRoleUntilAPersonClears(t *testing.T) {
	w := newWorld(t)
	task := w.task(ann, "flaky", work.CategoryReady)
	w.fail(task.ID, work.RoleBuild, "first")
	// A release neither counts nor starts the count again.
	run := w.agent(alice, acme, "builder")
	w.finish(run, w.claim(run, task.ID, work.RoleBuild).Claim, work.OutcomeReleased, "")
	// A lapse counts as a failure.
	lapser := w.agent(alice, acme, "builder")
	w.claim(lapser, task.ID, work.RoleBuild)
	w.clock.advance(work.DefaultLease + time.Minute)
	w.fail(task.ID, work.RoleReview, "another role counts on its own")
	assert.Empty(t, w.get(ann, task.ID).Task.OpenWaits)
	w.fail(task.ID, work.RoleBuild, "third")

	waits := w.get(ann, task.ID).Task.OpenWaits
	require.Len(t, waits, 1)
	blocked := waits[0]
	assert.Equal(t, work.WaitAttempts, blocked.Kind)
	assert.Equal(t, work.RoleBuild, blocked.Role)
	assert.Equal(t, int32(3), blocked.FailureCount)
	assert.Equal(t, []string{"third", "the lease ran out", "first"}, blocked.FailureReasons)

	next := w.agent(alice, acme, "builder")
	_, err := w.svc.Claim(w.ctx, next, work.ClaimInput{TaskID: task.ID, Role: work.RoleBuild})
	assert.ErrorIs(t, err, work.ErrWaiting)
	_, err = w.svc.ClearWait(w.ctx, next, blocked.ID)
	assert.ErrorIs(t, err, work.ErrPersonOnly)

	_, err = w.svc.ClearWait(w.ctx, ben, blocked.ID)
	require.NoError(t, err)
	_, err = w.svc.ClearWait(w.ctx, ben, blocked.ID)
	assert.ErrorIs(t, err, work.ErrConflict)
	// The count starts again: two more failures do not block.
	w.fail(task.ID, work.RoleBuild, "fourth")
	w.fail(task.ID, work.RoleBuild, "fifth")
	assert.Empty(t, w.get(ann, task.ID).Task.OpenWaits)
	w.fail(task.ID, work.RoleBuild, "sixth")
	assert.Len(t, w.get(ann, task.ID).Task.OpenWaits, 1)
}

func TestClaim_WhoeverBuiltItCannotReviewIt(t *testing.T) {
	w := newWorld(t)
	task := w.task(ann, "one", work.CategoryReady)
	for _, role := range []string{work.RoleBuild, work.RoleFix} {
		run := w.agent(alice, acme, "builder")
		w.finish(run, w.claim(run, task.ID, role).Claim, work.OutcomeDone, "")
		_, err := w.svc.Claim(w.ctx, run, work.ClaimInput{TaskID: task.ID, Role: work.RoleReview})
		assert.ErrorIs(t, err, work.ErrBuiltIt, role)
		got, err := w.svc.ClaimNext(w.ctx, run, work.ClaimNextInput{Role: work.RoleReview})
		require.NoError(t, err)
		assert.Nil(t, got, "claim next passes over what the run built")
	}
	reviewer := w.agent(alice, acme, "reviewer")
	got, err := w.svc.ClaimNext(w.ctx, reviewer, work.ClaimNextInput{Role: work.RoleReview})
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, task.ID, got.Task.ID)
}

func TestSweep_AppliesTheRunsState(t *testing.T) {
	w := newWorld(t)
	claimed := map[string]work.Claim{}
	tasks := map[string]string{}
	for _, name := range []string{"running", "paused", "expired", "ended", "failed"} {
		task := w.task(ann, name, work.CategoryReady)
		claimed[name] = w.claim(w.agent(alice, acme, "builder"), task.ID, work.RoleBuild).Claim
		tasks[name] = task.ID
	}
	w.claim(ann, w.task(ann, "a person's", work.CategoryReady).ID, work.RoleBuild)

	var listed []work.RunClaim
	for after := ""; ; {
		page, err := w.svc.ListRunClaims(context.Background(), after, 2)
		require.NoError(t, err)
		if len(page) == 0 {
			break
		}
		listed = append(listed, page...)
		after = page[len(page)-1].ID
	}
	require.Len(t, listed, len(claimed), "run claims only")
	byID := map[string]work.RunClaim{}
	for _, c := range listed {
		byID[c.ID] = c
	}
	sweep := func(name string, state work.RunState) {
		require.NoError(t, w.svc.SweepClaim(context.Background(), byID[claimed[name].ID], state))
	}
	stateOf := func(name string) work.ClaimState { return w.get(ann, tasks[name]).Claims[0].State }

	w.clock.advance(work.DefaultLease - work.PausedReleaseMargin - time.Minute)
	sweep("paused", work.RunPaused)
	assert.Equal(t, work.ClaimActive, stateOf("paused"), "its lease is not nearly over")
	w.clock.advance(2 * time.Minute)
	sweep("running", work.RunRunning)
	sweep("paused", work.RunPaused)
	w.clock.advance(work.PausedReleaseMargin)
	sweep("expired", work.RunPaused)
	sweep("ended", work.RunEnded)
	sweep("failed", work.RunFailed)
	for name, want := range map[string]work.ClaimState{
		"running": work.ClaimActive, "paused": work.ClaimReleased, "expired": work.ClaimReleased,
		"ended": work.ClaimReleased, "failed": work.ClaimFailed,
	} {
		assert.Equal(t, want, stateOf(name), name)
	}
	// A claim that ended since it was listed is left alone.
	sweep("ended", work.RunFailed)
	assert.Equal(t, work.ClaimReleased, stateOf("ended"))
	gone := byID[claimed["running"].ID]
	gone.ID = "no-such-claim"
	require.NoError(t, w.svc.SweepClaim(context.Background(), gone, work.RunEnded))

	held, err := w.svc.ListClaims(w.ctx, ann, work.ListClaimsInput{})
	require.NoError(t, err)
	for _, c := range held.Claims {
		assert.NotEqual(t, tasks["paused"], c.TaskID, "a paused run's claim is given back")
		require.NotNil(t, c.Task)
	}
	assert.Len(t, held.Claims, 2, "the running one and the person's")
}

// A proposal nobody accepted is not built by claiming it.
func TestClaim_ARunCannotDoTheWorkOfATaskStillInTriage(t *testing.T) {
	w := newWorld(t)
	task := w.task(ann, "a proposal", work.CategoryTriage)
	run := w.agent(alice, acme, "builder")
	for _, role := range []string{work.RoleBuild, work.RoleFix, work.RoleShip} {
		_, err := w.svc.Claim(w.ctx, run, work.ClaimInput{TaskID: task.ID, Role: role})
		assert.ErrorIs(t, err, work.ErrTriage, role)
		got, err := w.svc.ClaimNext(w.ctx, run, work.ClaimNextInput{Role: role, Filter: work.TaskFilter{Categories: []work.Category{work.CategoryTriage}}})
		require.NoError(t, err, role)
		assert.Nil(t, got, role)
	}

	// Sorting it is what triage is for, and a person is not limited.
	w.finish(run, w.claim(run, task.ID, "triage").Claim, work.OutcomeDone, "")
	sorter := w.agent(alice, acme, "sorter")
	got, err := w.svc.ClaimNext(w.ctx, sorter, work.ClaimNextInput{Role: "triage", Filter: work.TaskFilter{Categories: []work.Category{work.CategoryTriage}}})
	require.NoError(t, err)
	require.NotNil(t, got)
	reviewer := w.agent(alice, acme, "reviewer")
	w.claim(reviewer, task.ID, work.RoleReview)
	w.claim(ann, task.ID, work.RoleBuild)

	// A trigger's run accepts by moving it, and only then claims.
	unattended := w.agent(alice, acme, "nightly")
	unattended.MayAccept = true
	other := w.task(ann, "another", work.CategoryTriage)
	_, err = w.svc.Claim(w.ctx, unattended, work.ClaimInput{TaskID: other.ID, Role: work.RoleBuild})
	assert.ErrorIs(t, err, work.ErrTriage)
	w.move(unattended, other.ID, work.CategoryReady)
	held := w.claim(unattended, other.ID, work.RoleBuild)

	// A claim held before the task went back to triage carries on.
	w.move(ann, other.ID, work.CategoryTriage)
	again := w.claim(unattended, other.ID, work.RoleBuild)
	assert.True(t, again.AlreadyHeld)
	assert.Equal(t, held.Claim.ID, again.Claim.ID)
}
