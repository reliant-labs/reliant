// Copyright (c) 2026 Reliant Labs

package work_test

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/work"
)

func TestClaims_ExpiredBeyondCleanupBatch(t *testing.T) {
	for _, operation := range []string{"claim", "next", "renew", "finish", "move"} {
		t.Run(operation, func(t *testing.T) {
			w := newWorld(t)
			filler := w.task(ann, "filler", work.CategoryReady)
			target := w.task(ann, "target", work.CategoryReady)
			if filler.ID > target.ID {
				filler, target = target, filler
			}
			run := w.agent(alice, acme, "builder")
			old := w.claim(run, target.ID, work.RoleBuild).Claim
			w.clock.advance(work.DefaultLease + time.Minute)
			// Cleanup sorts by task ID. Leave the affected task beyond its batch.
			_, err := w.env.SQL.ExecContext(w.ctx, `INSERT INTO work_claims
    (id, org_id, task_id, role, holder_kind, run_id, user_id, fence, lease_until)
    SELECT 'expired-' || n, $1, $2, 'role-' || n, 'run', $3, $4, n, $5
    FROM generate_series(1, $6) n`, acme, filler.ID, run.RunID, alice, *old.LeaseUntil, work.MaxPageSize+1)
			require.NoError(t, err)
			ref := work.ClaimRef{ClaimID: old.ID, Fence: old.Fence}
			switch operation {
			case "claim":
				got := w.claim(run, target.ID, work.RoleBuild)
				assert.False(t, got.AlreadyHeld)
				assert.Greater(t, got.Claim.Fence, old.Fence)
			case "next":
				got, err := w.svc.ClaimNext(w.ctx, run, work.ClaimNextInput{Role: work.RoleBuild, Filter: work.TaskFilter{LaneIDs: []string{target.LaneID}, Search: target.Title}})
				require.NoError(t, err)
				require.NotNil(t, got)
				assert.Equal(t, target.ID, got.Task.ID)
				assert.NotEqual(t, old.ID, got.Claim.ID)
				assert.Greater(t, got.Claim.Fence, old.Fence)
			case "renew":
				_, err = w.svc.RenewClaim(w.ctx, run, ref)
				assert.ErrorIs(t, err, work.ErrStaleClaim)
			case "finish":
				_, err = w.svc.FinishClaim(w.ctx, run, work.FinishClaimInput{ClaimRef: ref, Outcome: work.OutcomeDone})
				assert.ErrorIs(t, err, work.ErrStaleClaim)
			case "move":
				_, err = w.svc.MoveTask(w.ctx, run, work.MoveTaskInput{TaskID: target.ID, ExpectedVersion: target.Version, LaneID: target.LaneID, Fence: old.Fence})
				assert.ErrorIs(t, err, work.ErrStaleClaim)
			}
		})
	}
}

func TestFailures_ReleasesDoNotTruncateStreak(t *testing.T) {
	w := newWorld(t)
	task := w.task(ann, "retry", work.CategoryReady)
	w.fail(task.ID, work.RoleBuild, "first")
	w.fail(task.ID, work.RoleBuild, "second")
	// Seed ordinary release history in bulk to keep this regression fast.
	_, err := w.env.SQL.ExecContext(w.ctx, `INSERT INTO work_claims
  (id, org_id, task_id, role, holder_kind, user_id, fence, state, ended_at)
  SELECT 'release-' || n, $1, $2, 'build', 'person', $3, n + 2, 'released', now()
  FROM generate_series(1, $4) n`, acme, task.ID, alice, work.MaxPageSize+1)
	require.NoError(t, err)
	_, err = w.env.SQL.ExecContext(w.ctx, `UPDATE work_tasks SET next_fence = $1 WHERE id = $2`, work.MaxPageSize+3, task.ID)
	require.NoError(t, err)
	w.fail(task.ID, work.RoleBuild, "third")
	waits := w.get(ann, task.ID).Task.OpenWaits
	require.Len(t, waits, 1)
	assert.Equal(t, work.WaitAttempts, waits[0].Kind)
	assert.Equal(t, int32(3), waits[0].FailureCount)
	assert.Equal(t, []string{"third", "second", "first"}, waits[0].FailureReasons)
}

func TestMoveTask_ConcurrentSameGapThenExplicitOrder(t *testing.T) {
	w := newWorld(t)
	a := w.task(ann, "a", work.CategoryReady)
	b := w.task(ann, "b", work.CategoryReady)
	c := w.task(ann, "c", work.CategoryReady)
	d := w.task(ann, "d", work.CategoryReady)
	for range 60 { // Also exercise renumbering while both movers target one gap.
		start := make(chan struct{})
		var wg sync.WaitGroup
		for _, task := range []work.Task{w.get(ann, c.ID).Task, w.get(ann, d.ID).Task} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, err := w.svc.MoveTask(w.ctx, ann, work.MoveTaskInput{TaskID: task.ID, ExpectedVersion: task.Version, LaneID: a.LaneID, AfterTaskID: a.ID})
				assert.NoError(t, err)
			}()
		}
		close(start)
		wg.Wait()
	}
	for _, before := range []bool{true, false} {
		in := work.MoveTaskInput{TaskID: c.ID, ExpectedVersion: w.get(ann, c.ID).Task.Version, LaneID: a.LaneID}
		if before {
			in.BeforeTaskID = d.ID
		} else {
			in.AfterTaskID = d.ID
		}
		_, err := w.svc.MoveTask(w.ctx, ann, in)
		require.NoError(t, err)
		listed, err := w.svc.ListTasks(w.ctx, ann, work.ListTasksInput{})
		require.NoError(t, err)
		want := []string{a.Title, c.Title, d.Title, b.Title}
		if !before {
			want = []string{a.Title, d.Title, c.Title, b.Title}
		}
		assert.Equal(t, want, titles(listed.Tasks))
	}
}
