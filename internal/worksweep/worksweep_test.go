// Copyright (c) 2026 Reliant Labs

package worksweep_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/dblock"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/work"
	"github.com/reliant-labs/reliant/internal/worksweep"
)

// The sweep over real Postgres: the real domain, the real workflow rows and
// the real advisory lock.

const (
	org    = "org-acme"
	member = "alice"
)

// grants says alice is in the org and the org has `work`.
type grants struct{}

func (grants) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	return userID == member && orgID == org, true, nil
}

func (grants) ResolveEntitledOrgs(context.Context, string) ([]string, error) {
	return []string{org}, nil
}

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(time.Millisecond)
	return c.now
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// runs is the workflow rows, with a read that fails for the runs in broken.
type runs struct {
	worksweep.Runs
	broken map[string]bool
}

func (r runs) LoadWorkflow(ctx context.Context, id string) (*core.Workflow, error) {
	if r.broken[id] {
		return nil, errors.New("connection reset")
	}
	return r.Runs.LoadWorkflow(ctx, id)
}

type world struct {
	t      *testing.T
	env    *storetest.Env
	clock  *clock
	svc    work.Service
	locks  dblock.Service
	sweep  *worksweep.Sweeper
	broken map[string]bool
	ctx    context.Context
	me     work.Actor
}

func newWorld(t *testing.T) *world {
	t.Helper()
	env := storetest.New(t)
	clk := &clock{now: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)}
	svc, err := work.New(work.Deps{DB: env.ORM, Gate: featuregate.NewEntitled(grants{}, grants{}), Membership: grants{}, Now: clk.Now})
	require.NoError(t, err)
	locks, err := dblock.New(dblock.Deps{Sessions: env.SQL})
	require.NoError(t, err)
	broken := map[string]bool{}
	sweeper, err := worksweep.New(worksweep.Deps{Claims: svc, Runs: runs{store.NewWorkflowExtStore(env.ORM), broken}, Locks: locks})
	require.NoError(t, err)
	return &world{t: t, env: env, clock: clk, svc: svc, locks: locks, sweep: sweeper, broken: broken,
		ctx: authz.WithViewerReads(authz.WithMembership(context.Background(), grants{})),
		me:  work.Actor{UserID: member, OrgID: org, Kind: work.ActorPerson}}
}

func (w *world) exec(q string, args ...any) {
	w.t.Helper()
	_, err := w.env.SQL.ExecContext(context.Background(), q, args...)
	require.NoError(w.t, err)
}

// setRun puts a run's root row in state, as the workflow's status writes do.
func (w *world) setRun(run work.Actor, status core.WorkflowStatus) {
	w.t.Helper()
	w.exec(`UPDATE workflows SET state = $2, stop_reason = $3 WHERE id = $1`, run.RunID, int32(status.State), int32(status.StopReason))
}

// run is a new run in its own chat, its root row active.
func (w *world) run(title string) work.Actor {
	w.t.Helper()
	id, now := uuid.NewString(), w.clock.Now()
	orgID := org
	require.NoError(w.t, store.CreateChat(w.ctx, w.env.ORM, &store.Chat{
		ID: id, Title: title, ProjectID: storetest.SeedProjectID, UserID: member, OrgID: &orgID,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	w.exec(`INSERT INTO workflows (id, chat_id, workflow_name, thread, state, stop_reason, created_at)
		VALUES ($1, $1, 'builder', $1, $2, 0, $3)`, id, int32(core.WorkflowStateActive), now)
	return work.Actor{UserID: member, OrgID: org, Kind: work.ActorAgent, RunID: id, ChatID: id}
}

func (w *world) task(taskID string) work.TaskDetail {
	w.t.Helper()
	got, err := w.svc.GetTask(w.ctx, w.me, work.GetTaskInput{TaskID: taskID})
	require.NoError(w.t, err)
	return got
}

// claimed is a task a new, running run holds build on.
func (w *world) claimed(title string) (string, work.Actor, work.Claim) {
	w.t.Helper()
	run := w.run(title)
	lanes, err := w.svc.ListLanes(w.ctx, w.me)
	require.NoError(w.t, err)
	var ready string
	for _, l := range lanes {
		if l.Category == work.CategoryReady {
			ready = l.ID
		}
	}
	task, err := w.svc.CreateTask(w.ctx, w.me, work.CreateTaskInput{Title: title, LaneID: ready})
	require.NoError(w.t, err)
	got, err := w.svc.Claim(w.ctx, run, work.ClaimInput{TaskID: task.ID, Role: work.RoleBuild})
	require.NoError(w.t, err)
	return task.ID, run, got.Claim
}

func (w *world) pass() {
	w.t.Helper()
	require.NoError(w.t, w.sweep.Pass(context.Background()))
}

// claimState is the claim's recorded state, read without the domain, whose
// reads lapse what is past its lease.
func (w *world) claimState(c work.Claim) work.ClaimState {
	w.t.Helper()
	var state string
	require.NoError(w.t, w.env.SQL.QueryRowContext(context.Background(), `SELECT state FROM work_claims WHERE id = $1`, c.ID).Scan(&state))
	return work.ClaimState(state)
}

func (w *world) events(taskID string, typ work.EventType) int {
	w.t.Helper()
	var n int
	require.NoError(w.t, w.env.SQL.QueryRowContext(context.Background(),
		`SELECT count(*) FROM work_events WHERE task_id = $1 AND type = $2`, taskID, string(typ)).Scan(&n))
	return n
}

// A live run keeps its claim for as long as it lives, waiting included: a run
// blocked on a question or an approval is still active in its row.
func TestPass_ALiveRunKeepsItsClaimPastTheLease(t *testing.T) {
	w := newWorld(t)
	_, _, working := w.claimed("working")
	_, asking, waiting := w.claimed("waiting")
	w.exec(`INSERT INTO questions (id, chat_id, workflow_id, temporal_workflow_id, thread_id, step_id, status, created_at)
		VALUES ($1, $2, $2, $2, $2, 'ask', 1, now())`, uuid.NewString(), asking.RunID)
	_, queued, pending := w.claimed("queued")
	w.setRun(queued, core.WorkflowStatus{State: core.WorkflowStatePending})

	// A day, as long as a question waits, in passes a lease would not cover.
	for range 24 * 60 / 10 {
		w.clock.advance(10 * time.Minute)
		w.pass()
	}
	for name, c := range map[string]work.Claim{"working": working, "waiting": waiting, "queued": pending} {
		assert.Equal(t, work.ClaimActive, w.claimState(c), name)
	}

	// The wait times out and the run goes on to its end: the claim follows.
	w.setRun(asking, core.Completed())
	w.pass()
	assert.Equal(t, work.ClaimReleased, w.claimState(waiting), "not renewed for ever")
}

func TestPass_EndsWhatTheRunNoLongerHolds(t *testing.T) {
	w := newWorld(t)
	type held struct {
		task  string
		run   work.Actor
		claim work.Claim
	}
	all := map[string]held{}
	for _, name := range []string{"completed", "cancelled", "failed", "deleted", "paused", "unreadable", "unspecified"} {
		task, run, claim := w.claimed(name)
		all[name] = held{task, run, claim}
	}
	w.setRun(all["completed"].run, core.Completed())
	w.setRun(all["cancelled"].run, core.Cancelled())
	w.setRun(all["failed"].run, core.Failed())
	w.exec(`DELETE FROM workflows WHERE id = $1`, all["deleted"].run.RunID)
	w.setRun(all["paused"].run, core.Paused())
	w.setRun(all["unreadable"].run, core.Completed())
	w.broken[all["unreadable"].run.RunID] = true
	w.setRun(all["unspecified"].run, core.Stopped(core.StopReasonUnspecified))

	// The one that cannot be read is reported, and holds up no other.
	err := w.sweep.Pass(context.Background())
	require.ErrorContains(t, err, "1 claims not swept")
	require.ErrorContains(t, err, all["unreadable"].claim.ID)

	for name, want := range map[string]work.ClaimState{
		"completed": work.ClaimReleased, "cancelled": work.ClaimReleased, "failed": work.ClaimFailed,
		"deleted": work.ClaimReleased, "paused": work.ClaimActive, "unreadable": work.ClaimActive,
		"unspecified": work.ClaimActive,
	} {
		assert.Equal(t, want, w.claimState(all[name].claim), name)
	}

	// Nothing renews the three left.
	w.clock.advance(work.DefaultLease)
	require.Error(t, w.sweep.Pass(context.Background()))
	assert.Equal(t, work.ClaimReleased, w.claimState(all["paused"].claim), "a paused run is not renewed")
	for _, name := range []string{"unreadable", "unspecified"} {
		var past bool
		require.NoError(t, w.env.SQL.QueryRowContext(context.Background(),
			`SELECT lease_until <= $2 FROM work_claims WHERE id = $1`, all[name].claim.ID, w.clock.Now()).Scan(&past))
		assert.True(t, past, "%s: the lease was left as it was", name)
	}
}

// A person takes a claim back from a run that is waiting or working, and the
// sweep does not give it back.
func TestPass_DoesNotBringBackAReleasedClaim(t *testing.T) {
	w := newWorld(t)
	task, run, claim := w.claimed("taken back")
	_, err := w.svc.FinishClaim(w.ctx, w.me, work.FinishClaimInput{
		ClaimRef: work.ClaimRef{ClaimID: claim.ID}, Outcome: work.OutcomeReleased,
	})
	require.NoError(t, err)

	w.pass()
	w.clock.advance(work.DefaultLease)
	w.pass()

	assert.Equal(t, work.ClaimReleased, w.claimState(claim))
	_, err = w.svc.RenewClaim(w.ctx, run, work.ClaimRef{ClaimID: claim.ID, Fence: claim.Fence})
	assert.ErrorIs(t, err, work.ErrStaleClaim)
	_, err = w.svc.FinishClaim(w.ctx, run, work.FinishClaimInput{
		ClaimRef: work.ClaimRef{ClaimID: claim.ID, Fence: claim.Fence}, Outcome: work.OutcomeDone,
	})
	assert.ErrorIs(t, err, work.ErrStaleClaim)
	got := w.task(task)
	_, err = w.svc.MoveTask(w.ctx, run, work.MoveTaskInput{
		TaskID: task, ExpectedVersion: got.Task.Version, LaneID: got.Task.LaneID, Fence: claim.Fence,
	})
	assert.ErrorIs(t, err, work.ErrStaleClaim)
	assert.Equal(t, 1, w.events(task, work.EventTaskClaimReleased))
}

// A paused run's claim is given back while its lease still has a margin, so no
// read finds it expired, and it is not a failed attempt.
func TestPass_ReleasesAPausedRunsClaimBeforeItCanLapse(t *testing.T) {
	w := newWorld(t)
	task, run, claim := w.claimed("stopped")
	w.setRun(run, core.Paused())

	// Passes until the margin is reached leave it.
	w.clock.advance(work.DefaultLease - work.PausedReleaseMargin - time.Minute)
	w.pass()
	assert.Equal(t, work.ClaimActive, w.claimState(claim))

	// Several passes are missed; the next still comes before the lease ends.
	w.clock.advance(work.PausedReleaseMargin - time.Minute)
	w.pass()
	got := w.task(task)
	require.Len(t, got.Claims, 1)
	assert.Equal(t, work.ClaimReleased, got.Claims[0].State)
	assert.Equal(t, "the run was paused", got.Claims[0].Reason)
	assert.Equal(t, 1, w.events(task, work.EventTaskClaimReleased))
	assert.Zero(t, w.events(task, work.EventTaskClaimFailed))
}

// Three failed runs in a row block a role. A run that was paused in between is
// no attempt: it neither counts nor starts the count again.
func TestPass_APauseNeitherCountsNorRestartsTheFailureCount(t *testing.T) {
	w := newWorld(t)
	task, run, _ := w.claimed("keeps failing")
	end := func(run work.Actor, status core.WorkflowStatus) {
		w.setRun(run, status)
		w.clock.advance(work.DefaultLease)
		w.pass()
	}
	again := func() work.Actor {
		next := w.run("again")
		_, err := w.svc.Claim(w.ctx, next, work.ClaimInput{TaskID: task, Role: work.RoleBuild})
		require.NoError(t, err)
		return next
	}

	end(run, core.Paused())
	end(again(), core.Failed())
	end(again(), core.Paused())
	end(again(), core.Failed())
	end(again(), core.Paused())
	assert.Empty(t, w.task(task).Task.OpenWaits, "two failures, three pauses")

	end(again(), core.Failed())
	waits := w.task(task).Task.OpenWaits
	require.Len(t, waits, 1, "the third failure")
	assert.Equal(t, work.WaitAttempts, waits[0].Kind)
}

// An unattended run that paused itself and never recovers ends failed, and that
// is what counts: the claim is still held when it does, though the sweep saw it
// paused at every pass in between.
func TestPass_ARunThatGivesUpAfterItsPausesCountsAsFailed(t *testing.T) {
	w := newWorld(t)
	task, run, claim := w.claimed("never recovers")
	w.setRun(run, core.Paused())

	// The self-resume ladder's waits, and a minute for each retried step.
	for range 39 {
		w.clock.advance(time.Minute)
		w.pass()
	}
	require.Equal(t, work.ClaimActive, w.claimState(claim))
	w.setRun(run, core.Failed())
	w.pass()

	assert.Equal(t, work.ClaimFailed, w.claimState(claim))
	assert.Equal(t, 1, w.events(task, work.EventTaskClaimFailed))
}

// The sweep and a read of the org both end claims past their lease; each claim
// ends once, with one event.
func TestPass_AndAReadEndAClaimOnce(t *testing.T) {
	w := newWorld(t)
	tasks := make([]string, 8)
	for i := range tasks {
		task, run, _ := w.claimed(fmt.Sprintf("paused %d", i))
		w.setRun(run, core.Paused())
		tasks[i] = task
	}
	w.clock.advance(work.DefaultLease + time.Minute)

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(2)
	go func() { defer wg.Done(); errs <- w.sweep.Pass(context.Background()) }()
	go func() {
		defer wg.Done()
		// Claiming anything lapses the org's expired claims first.
		_, err := w.svc.ClaimNext(w.ctx, w.me, work.ClaimNextInput{Role: work.RoleShip})
		errs <- err
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	for _, task := range tasks {
		// Lapsed by the read, or released by the sweep.
		assert.Equal(t, 1, w.events(task, work.EventTaskClaimFailed)+w.events(task, work.EventTaskClaimReleased), task)
	}
}

// meanwhile is something that happens between the sweep's list and its apply;
// the run's row then reads as status.
type meanwhile struct {
	do     func()
	status core.WorkflowStatus
}

func (m meanwhile) LoadWorkflow(context.Context, string) (*core.Workflow, error) {
	m.do()
	return &core.Workflow{Status: m.status}, nil
}

func TestPass_LeavesAClaimRenewedSinceItWasListed(t *testing.T) {
	w := newWorld(t)
	task, run, claim := w.claimed("claimed again")
	// The chat's next turn claims again, and the row read is the last turn's.
	sweeper, err := worksweep.New(worksweep.Deps{Claims: w.svc, Locks: w.locks, Runs: meanwhile{func() {
		got, err := w.svc.Claim(w.ctx, run, work.ClaimInput{TaskID: task, Role: work.RoleBuild})
		require.NoError(t, err)
		require.True(t, got.AlreadyHeld)
	}, core.Completed()}})
	require.NoError(t, err)

	require.NoError(t, sweeper.Pass(context.Background()))
	assert.Equal(t, work.ClaimActive, w.claimState(claim))
}

// A running run's claim that is past its lease is the sweep's to renew and the
// next claim's to lapse, whichever takes the task first. It is never both.
func TestPass_AnExpiredClaimOfARunningRunIsRenewedOrLapsedNeverBoth(t *testing.T) {
	// Claiming anything lapses the org's expired claims first.
	claimSomething := func(t *testing.T, w *world) {
		_, err := w.svc.ClaimNext(w.ctx, w.me, work.ClaimNextInput{Role: work.RoleShip})
		require.NoError(t, err)
	}
	t.Run("the sweep first", func(t *testing.T) {
		w := newWorld(t)
		task, _, claim := w.claimed("renewed")
		w.clock.advance(work.DefaultLease + time.Minute)
		w.pass()
		claimSomething(t, w)
		assert.Equal(t, work.ClaimActive, w.claimState(claim))
		assert.Zero(t, w.events(task, work.EventTaskClaimFailed))
	})
	t.Run("the lapse first, after the list", func(t *testing.T) {
		w := newWorld(t)
		task, _, claim := w.claimed("lapsed")
		w.clock.advance(work.DefaultLease + time.Minute)
		sweeper, err := worksweep.New(worksweep.Deps{Claims: w.svc, Locks: w.locks,
			Runs: meanwhile{func() { claimSomething(t, w) }, core.Active()}})
		require.NoError(t, err)
		require.NoError(t, sweeper.Pass(context.Background()))
		assert.Equal(t, work.ClaimLapsed, w.claimState(claim))
		assert.Equal(t, 1, w.events(task, work.EventTaskClaimFailed))
	})
}

// One worker passes at a time.
func TestPass_LeavesItToTheWorkerHoldingTheLock(t *testing.T) {
	w := newWorld(t)
	_, run, claim := w.claimed("done")
	w.setRun(run, core.Completed())

	release, ok, err := w.locks.TryLock(context.Background(), dblock.WorkClaimSweep)
	require.NoError(t, err)
	require.True(t, ok)
	w.pass()
	assert.Equal(t, work.ClaimActive, w.claimState(claim))

	release()
	w.pass()
	assert.Equal(t, work.ClaimReleased, w.claimState(claim))
}

// pages serves n claims a page at a time and counts what was swept.
type pages struct {
	ids    []string
	listed int
	swept  []string
}

func (p *pages) ListRunClaims(_ context.Context, after string, limit int) ([]work.RunClaim, error) {
	p.listed++
	var out []work.RunClaim
	for _, id := range p.ids {
		if id > after && len(out) < limit {
			out = append(out, work.RunClaim{ID: id, RunID: id})
		}
	}
	return out, nil
}

func (p *pages) SweepClaim(_ context.Context, c work.RunClaim, _ work.RunState) error {
	p.swept = append(p.swept, c.ID)
	return nil
}

type live struct{}

func (live) LoadWorkflow(context.Context, string) (*core.Workflow, error) {
	return &core.Workflow{Status: core.Active()}, nil
}

type lock struct{ taken int }

func (l *lock) TryLock(context.Context, dblock.Key) (func(), bool, error) {
	l.taken++
	return func() {}, true, nil
}

func TestPass_ReadsEveryPageAndCostsOneQueryWithNoClaims(t *testing.T) {
	for _, n := range []int{0, 1, work.MaxPageSize, 2*work.MaxPageSize + 1} {
		claims, locks := &pages{}, &lock{}
		for i := range n {
			claims.ids = append(claims.ids, fmt.Sprintf("claim-%04d", i))
		}
		sweeper, err := worksweep.New(worksweep.Deps{Claims: claims, Runs: live{}, Locks: locks})
		require.NoError(t, err)
		require.NoError(t, sweeper.Pass(context.Background()))
		assert.Equal(t, claims.ids, claims.swept, "%d claims", n)
		if n == 0 {
			assert.Equal(t, 1, claims.listed, "one query")
			assert.Zero(t, locks.taken, "and no lock")
		}
	}
}
