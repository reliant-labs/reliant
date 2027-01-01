// Copyright (c) 2026 Reliant Labs

package work_test

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/work"
)

func TestClaims_ExpiredBeyondCleanupBatch(t *testing.T) {
	for _, operation := range []string{"claim", "next", "renew", "finish", "move", "claim-wait", "next-wait", "renew-wait", "finish-wait", "move-wait"} {
		t.Run(operation, func(t *testing.T) {
			w := newWorld(t)
			filler := w.task(ann, "filler", work.CategoryReady)
			target := w.task(ann, "target", work.CategoryReady)
			if filler.ID > target.ID {
				filler, target = target, filler
			}
			attemptsWait := strings.HasSuffix(operation, "-wait")
			if attemptsWait {
				for range work.MaxFailedAttempts - 1 {
					previous := w.claim(w.agent(alice, acme, "builder"), target.ID, work.RoleBuild).Claim
					w.clock.advance(work.DefaultLease + time.Minute)
					require.NoError(t, w.svc.SweepClaim(w.ctx, work.RunClaim{ID: previous.ID, OrgID: acme, TaskID: target.ID, Fence: previous.Fence}, work.RunPaused))
				}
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
			case "claim-wait":
				_, err = w.svc.Claim(w.ctx, run, work.ClaimInput{TaskID: target.ID, Role: work.RoleBuild})
				assert.ErrorIs(t, err, work.ErrWaiting)
			case "next-wait":
				got, err := w.svc.ClaimNext(w.ctx, run, work.ClaimNextInput{Role: work.RoleBuild, Filter: work.TaskFilter{LaneIDs: []string{target.LaneID}, Search: target.Title}})
				require.NoError(t, err)
				assert.Nil(t, got)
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
			case "renew", "renew-wait":
				_, err = w.svc.RenewClaim(w.ctx, run, ref)
				assert.ErrorIs(t, err, work.ErrStaleClaim)
			case "finish", "finish-wait":
				_, err = w.svc.FinishClaim(w.ctx, run, work.FinishClaimInput{ClaimRef: ref, Outcome: work.OutcomeDone})
				assert.ErrorIs(t, err, work.ErrStaleClaim)
			case "move", "move-wait":
				_, err = w.svc.MoveTask(w.ctx, run, work.MoveTaskInput{TaskID: target.ID, ExpectedVersion: target.Version, LaneID: target.LaneID, Fence: old.Fence})
				assert.ErrorIs(t, err, work.ErrStaleClaim)
			}
			// Check storage before any read-side cleanup could hide a rollback.
			assertLapsed := func() {
				var state, reason string
				var ended time.Time
				require.NoError(t, w.env.SQL.QueryRowContext(w.ctx, `SELECT state, reason, ended_at FROM work_claims WHERE id = $1`, old.ID).Scan(&state, &reason, &ended))
				assert.Equal(t, string(work.ClaimLapsed), state)
				assert.Equal(t, "the lease ran out", reason)
				assert.False(t, ended.IsZero())
			}
			assertLapsed()
			require.NoError(t, w.svc.SweepClaim(w.ctx, work.RunClaim{ID: old.ID, OrgID: acme, TaskID: target.ID, Fence: old.Fence}, work.RunRunning))
			assertLapsed()
			wantFailures := 1
			if attemptsWait {
				wantFailures = work.MaxFailedAttempts
			}
			assert.Len(t, w.events(ann, target.ID, work.EventTaskClaimFailed), wantFailures)
			got := w.get(ann, target.ID).Task
			assert.Equal(t, target.Version, got.Version)
			assert.Equal(t, target.LaneID, got.LaneID)
			if attemptsWait {
				require.Len(t, got.OpenWaits, 1)
				assert.Equal(t, work.WaitAttempts, got.OpenWaits[0].Kind)
				assert.Equal(t, int32(work.MaxFailedAttempts), got.OpenWaits[0].FailureCount)
			} else {
				assert.Empty(t, got.OpenWaits)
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
