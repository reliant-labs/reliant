// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectpurge"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// purgeRun is a purge of the seeded project, 75 chats (three batches), on a
// clock the test moves. between runs after each batch is thinned, before its
// chats go, given the batch's number from 1.
type purgeRun struct {
	env     *storetest.Env
	due     time.Time
	now     time.Time
	batches int
}

// newPurgeRun installs DeleteUserProject's package-wide hook, so its tests are
// not parallel. seed adds to the project before it is scheduled, after which
// it takes no more.
func newPurgeRun(t *testing.T, between func(ctx context.Context, r *purgeRun, batch int), seed ...func(env *storetest.Env)) *purgeRun {
	t.Helper()
	due := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC) // fixture data, not a clock
	r := &purgeRun{env: storetest.New(t), due: due, now: due}
	mustExec(t, r.env, `INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active)
		SELECT 'claim-chat-' || lpad(n::text, 3, '0'), 'c', $1, $2, now(), now(), now() FROM generate_series(1, 75) n`,
		storetest.SeedProjectID, storetest.SeedUserID)
	for _, add := range seed {
		add(r.env)
	}
	mustExec(t, r.env, `UPDATE projects SET delete_after = $2 WHERE id = $1`, storetest.SeedProjectID, due)
	t.Cleanup(store.SetProjectDeleteAfterThin(func(ctx context.Context, id string) {
		if id == storetest.SeedProjectID {
			r.batches++
			between(ctx, r, r.batches)
		}
	}))
	return r
}

// worker is a worker replica on the run's clock.
func (r *purgeRun) worker() projectpurge.Service {
	return projectpurge.New(projectpurge.Deps{DB: r.env.ORM, Now: func() time.Time { return r.now }})
}

func (r *purgeRun) pass(ctx context.Context) (projectpurge.Result, error) {
	return r.worker().PurgeDueProjects(ctx, r.now, projectpurge.Lease, 50)
}

func (r *purgeRun) left(t *testing.T) (projects, chats int) {
	t.Helper()
	if err := r.env.SQL.QueryRow(`SELECT (SELECT count(*) FROM projects WHERE id = $1), (SELECT count(*) FROM chats WHERE project_id = $1)`,
		storetest.SeedProjectID).Scan(&projects, &chats); err != nil {
		t.Fatal(err)
	}
	return projects, chats
}

// A purge longer than the lease keeps its project. Without renewal a second
// worker took it at the lease's end, purged it beside the first, and both
// reported it purged.
func TestALongPurgeKeepsItsClaim(t *testing.T) {
	r := newPurgeRun(t, func(ctx context.Context, r *purgeRun, batch int) {
		r.now = r.now.Add(40 * time.Minute)
		// The claim is as old as the last renewal: 40 minutes, not 80 or 120.
		res, err := r.pass(ctx)
		if err != nil || res != (projectpurge.Result{}) {
			t.Errorf("batch %d: another worker's pass did %+v, %v; want nothing", batch, res, err)
		}
	})
	res, err := r.pass(context.Background())
	if err != nil || res.Purged != 1 || res.Failed != 0 {
		t.Fatalf("the purge ended %+v, %v; want one purged", res, err)
	}
	if r.batches != 3 {
		t.Errorf("%d batches were thinned, want 3 by one purge alone", r.batches)
	}
	if projects, chats := r.left(t); projects != 0 || chats != 0 {
		t.Errorf("%d projects and %d chats left, want none", projects, chats)
	}
}

// A worker that dies renews nothing, so another takes its project once the
// lease has passed since its last renewal, and not before.
func TestADeadPurgesProjectIsTakenAfterTheLease(t *testing.T) {
	type died struct{}
	r := newPurgeRun(t, func(_ context.Context, r *purgeRun, batch int) {
		r.now = r.now.Add(40 * time.Minute)
		if batch == 2 {
			panic(died{})
		}
	})
	func() {
		defer func() {
			if _, ok := recover().(died); !ok {
				t.Fatal("the purge did not die in its second batch")
			}
		}()
		_, _ = r.pass(context.Background())
	}()
	renewed := r.due.Add(40 * time.Minute) // before the second batch

	r.now = renewed.Add(projectpurge.Lease - time.Minute)
	if res, err := r.pass(context.Background()); err != nil || res != (projectpurge.Result{}) {
		t.Fatalf("inside the lease a pass did %+v, %v; want nothing", res, err)
	}
	r.now = renewed.Add(projectpurge.Lease + time.Minute)
	if res, err := r.pass(context.Background()); err != nil || res.Purged != 1 {
		t.Fatalf("after the lease a pass did %+v, %v; want one purged", res, err)
	}
}

// A purge whose project another purge took, or that was restored or changed
// owner, stops at its next renewal, says so, and counts it neither purged nor
// failed. What it had not reached is still there.
func TestAPurgeThatLostItsClaimStops(t *testing.T) {
	for _, c := range []struct{ name, sql string }{
		{"another purge took it", `UPDATE projects SET purge_started_at = purge_started_at + interval '1 minute' WHERE id = $1`},
		{"it was restored", `UPDATE projects SET delete_after = NULL, purge_started_at = NULL WHERE id = $1`},
		{"it was restored and scheduled again", `UPDATE projects SET purge_started_at = NULL WHERE id = $1`},
		{"it changed owner", `UPDATE projects SET user_id = 'someone-else' WHERE id = $1`},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newPurgeRun(t, func(_ context.Context, r *purgeRun, batch int) {
				if batch == 2 {
					mustExec(t, r.env, c.sql, storetest.SeedProjectID)
					r.now = r.now.Add(6 * time.Minute)
				}
			})
			res, err := r.pass(context.Background())
			if err != nil || res != (projectpurge.Result{}) {
				t.Errorf("the pass ended %+v, %v; want neither purged nor failed", res, err)
			}
			if projects, chats := r.left(t); projects != 1 || chats != 50 {
				t.Errorf("%d projects and %d chats left, want the project and the 50 chats after the first batch", projects, chats)
			}
		})
	}
}

// The project row goes only under its claim, however recently it was renewed:
// a purge that lost it after its last renewal does not delete the project.
func TestAPurgeDeletesTheProjectOnlyUnderItsClaim(t *testing.T) {
	r := newPurgeRun(t, func(context.Context, *purgeRun, int) {})
	defer store.SetProjectDeleteBeforeFinal(func(_ context.Context, id string) {
		if id == storetest.SeedProjectID {
			mustExec(t, r.env, `UPDATE projects SET delete_after = NULL, purge_started_at = NULL WHERE id = $1`, id)
		}
	})()
	res, err := r.pass(context.Background())
	if err != nil || res != (projectpurge.Result{}) {
		t.Errorf("the pass ended %+v, %v; want neither purged nor failed", res, err)
	}
	if projects, _ := r.left(t); projects != 1 {
		t.Error("the purge deleted a project it no longer held")
	}
}

// An immediate purge that its budget stops gives up its claim, though it had
// just renewed it, so the worker's next pass takes the project.
func TestAnImmediatePurgeThatRunsOutOfTimeIsTakenAtOnce(t *testing.T) {
	budget, stop := context.WithCancel(context.Background())
	defer stop()
	r := newPurgeRun(t, func(_ context.Context, r *purgeRun, batch int) {
		r.now = r.now.Add(20 * time.Minute)
		if batch == 2 {
			stop()
		}
	})
	claim, err := r.worker().ClaimProjectPurgeNow(budget, storetest.SeedProjectID, core.ProjectDecision{OwnerUserID: storetest.SeedUserID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.worker().PurgeClaimedProject(budget, claim); !errors.Is(err, context.Canceled) {
		t.Fatalf("the purge ended %v, want it stopped by its budget", err)
	}
	if projects, chats := r.left(t); projects != 1 || chats != 50 {
		t.Fatalf("%d projects and %d chats left, want it stopped after the first batch", projects, chats)
	}
	r.now = r.now.Add(time.Minute)
	if res, err := r.pass(context.Background()); err != nil || res.Purged != 1 {
		t.Errorf("the next pass did %+v, %v; want one purged", res, err)
	}
}

// Purging at once takes the project from the worker's purge already running:
// that one stops, and one purge reports it.
func TestPurgingNowTakesTheProjectFromARunningPurge(t *testing.T) {
	r := newPurgeRun(t, func(ctx context.Context, r *purgeRun, batch int) {
		if batch != 2 {
			return
		}
		r.now = r.now.Add(6 * time.Minute)
		claim, err := r.worker().ClaimProjectPurgeNow(ctx, storetest.SeedProjectID, core.ProjectDecision{OwnerUserID: storetest.SeedUserID})
		if err != nil {
			t.Fatal(err)
		}
		r.now = r.now.Add(6 * time.Minute)
		if _, err := r.worker().PurgeClaimedProject(ctx, claim); err != nil {
			t.Errorf("the immediate purge: %v", err)
		}
	})
	res, err := r.pass(context.Background())
	if err != nil || res != (projectpurge.Result{}) {
		t.Errorf("the worker's purge ended %+v, %v; want neither purged nor failed", res, err)
	}
	if projects, chats := r.left(t); projects != 0 || chats != 0 {
		t.Errorf("%d projects and %d chats left, want none", projects, chats)
	}
}

// One worktree's updates go in slices, and the claim is renewed between them:
// a purge can spend longer than the lease there, before its first chat. One
// whose project another worker took after a slice deletes no further slice.
func TestAPurgeRenewsItsClaimBetweenAWorktreesSlices(t *testing.T) {
	const updates, slice = 12, 4
	for _, c := range []struct {
		name       string
		taken      bool
		wantErr    error
		wantLeft   int
		wantClaims int
	}{
		{name: "it keeps the project", wantClaims: 3},
		{name: "another worker took it after the first slice", taken: true, wantErr: core.ErrProjectPurgeClaimLost, wantLeft: updates - slice, wantClaims: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			r := newPurgeRun(t, func(context.Context, *purgeRun, int) {}, func(env *storetest.Env) {
				mustExec(t, env, `INSERT INTO worktrees (id, project_id, name, path, branch, base_branch, created_at, updated_at, last_active)
					VALUES ('claim-wt', $1, 'claim-wt', '/srv/claim-wt', 'b', 'main', now(), now(), now())`, storetest.SeedProjectID)
				mustExec(t, env, `INSERT INTO user_updates (id, user_id, sequence_number, project_id, worktree_id, update_type, entity_type, entity_id, data, created_at)
					SELECT 'claim-uu-' || n, $1, 100000 + n, $2, 'claim-wt', 19, 1, 'claim-wt', '{}', now()
					FROM generate_series(1, $3::int) n`, storetest.SeedUserID, storetest.SeedProjectID, updates)
			})
			state := func() (left int, claimedAt time.Time) {
				t.Helper()
				if err := r.env.SQL.QueryRow(`SELECT (SELECT count(*) FROM user_updates WHERE worktree_id = 'claim-wt'), purge_started_at
					FROM projects WHERE id = $1`, storetest.SeedProjectID).Scan(&left, &claimedAt); err != nil {
					t.Fatal(err)
				}
				return left, claimedAt
			}

			claim, claimed, err := store.ClaimProjectPurge(ctx, r.env.ORM, storetest.SeedProjectID, r.now, projectpurge.Lease)
			if err != nil || !claimed {
				t.Fatalf("claimed %v, %v; want the project", claimed, err)
			}
			const every = 5 * time.Minute
			hold := store.HoldProjectPurge(claim, every, func() time.Time { return r.now })

			// Each slice takes longer than a renewal is due in. claims is the
			// claim each slice of the worktree's updates was deleted under.
			seen, claims := updates, map[int64]bool{}
			err = store.DeleteClaimedProjectInSlices(ctx, r.env.ORM, hold, slice, func() {
				left, at := state()
				if left == seen {
					return
				}
				seen = left
				claims[at.UnixMicro()] = true
				r.now = r.now.Add(every + time.Minute)
				if c.taken {
					mustExec(t, r.env, `UPDATE projects SET purge_started_at = purge_started_at + interval '1 minute' WHERE id = $1`, storetest.SeedProjectID)
				}
			})
			if !errors.Is(err, c.wantErr) {
				t.Fatalf("the purge ended %v, want %v", err, c.wantErr)
			}
			if len(claims) != c.wantClaims {
				t.Errorf("the slices were deleted under %d claims, want %d: one renewed before each", len(claims), c.wantClaims)
			}
			if seen != c.wantLeft {
				t.Errorf("%d of the worktree's %d updates left, want %d", seen, updates, c.wantLeft)
			}
			if c.taken {
				if projects, chats := r.left(t); projects != 1 || chats != 75 {
					t.Errorf("%d projects and %d chats left, want the project and its 75 chats", projects, chats)
				}
				if left, _ := state(); left != c.wantLeft {
					t.Errorf("%d updates left at the end, want %d", left, c.wantLeft)
				}
			}
		})
	}
}
