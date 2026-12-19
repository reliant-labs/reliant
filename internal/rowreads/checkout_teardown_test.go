// Copyright (c) 2026 Reliant Labs
package rowreads

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// checkoutFixture is a project with a checkout recorded on two machines.
type checkoutFixture struct {
	repo            *db.TestDB
	rows            Reads
	pid             string
	here, elsewhere string
}

func newCheckoutFixture(t *testing.T) checkoutFixture {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	project, err := store.GetProject(ctx, repo.ORM(), "test-project")
	require.NoError(t, err)
	f := checkoutFixture{repo: repo, rows: Of(repo), pid: project.ID, here: "d-here", elsewhere: "d-elsewhere"}
	for _, id := range []string{f.here, f.elsewhere} {
		// A detach records a detachment, which names a real machine.
		require.NoError(t, f.rows.UpsertDaemon(ctx, &db.Daemon{ID: id, UserID: project.UserID}))
		require.NoError(t, f.rows.UpsertProjectDaemon(ctx, f.pid, id, "/clone", nil))
	}
	return f
}

func (f checkoutFixture) workspace(id, daemonID string) *core.Worktree {
	at := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	return &core.Worktree{
		ID: id, Name: id, Path: "/ws/" + id, Branch: "b-" + id, BaseBranch: "main",
		ProjectID: f.pid, Status: 1, DaemonID: &daemonID,
		CreatedAt: at, UpdatedAt: at, LastActive: at,
	}
}

func (f checkoutFixture) countOn(t *testing.T, ctx context.Context, daemonID string) int {
	t.Helper()
	rows, err := f.rows.ListWorktrees(ctx, core.WorktreeFilters{ProjectID: &f.pid, DaemonID: &daemonID})
	require.NoError(t, err)
	return len(rows)
}

// waitForBlockedLockWaiter returns once a session of this test's database is
// queued on an advisory lock it has not been granted: the create under test
// reached the shared lock and is held back by the exclusive one.
func (f checkoutFixture) waitForBlockedLockWaiter(t *testing.T, created <-chan error) {
	t.Helper()
	ctx := context.Background()
	for {
		var waiting int
		require.NoError(t, f.repo.ORM().Bun().NewRaw(`SELECT count(*) FROM pg_locks l
			JOIN pg_database d ON d.oid = l.database
			WHERE l.locktype = 'advisory' AND NOT l.granted AND d.datname = current_database()`).Scan(ctx, &waiting))
		if waiting > 0 {
			return
		}
		select {
		case err := <-created:
			t.Fatalf("a workspace of the checkout was inserted while its detach held the lock (err %v)", err)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// A detach runs its workspace guard under the checkout's exclusive lock; a
// branch workspace of that checkout is inserted under the shared side. So a
// create that arrives after the guard read "no workspaces" waits until the
// detach has committed, instead of landing a workspace of a checkout the
// detach then forgets; and one that committed before is what the guard reads.
func TestDetachProjectFromDaemon_HoldsBackWorkspaceInsertsUntilDone(t *testing.T) {
	t.Parallel()
	f := newCheckoutFixture(t)
	ctx := context.Background()

	// Committed before the detach takes the lock: its guard reads it.
	require.NoError(t, f.rows.CreateWorktree(ctx, f.workspace("before", f.elsewhere)))
	require.NoError(t, store.DetachProjectFromDaemon(ctx, f.repo.ORM(), f.pid, f.elsewhere, "/clone", func(lockedCtx context.Context) error {
		assert.Equal(t, 1, f.countOn(t, lockedCtx, f.elsewhere), "the guard reads a workspace committed before the lock")
		return core.ErrNothingToDetach
	}))

	guarded, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- store.DetachProjectFromDaemon(ctx, f.repo.ORM(), f.pid, f.here, "/clone", func(lockedCtx context.Context) error {
			if n := f.countOn(t, lockedCtx, f.here); n != 0 {
				t.Errorf("the guard read %d workspaces, want 0", n)
			}
			close(guarded)
			<-release // the rest of the detach's transaction runs after this
			return nil
		})
	}()
	<-guarded

	created := make(chan error, 1)
	go func() { created <- f.rows.CreateWorktree(ctx, f.workspace("during", f.here)) }()
	// A workspace of another machine's checkout does not wait on this one.
	require.NoError(t, f.rows.CreateWorktree(ctx, f.workspace("other-machine", f.elsewhere)))
	// The create is queued on the checkout's lock, not merely slow to start.
	f.waitForBlockedLockWaiter(t, created)
	assert.Equal(t, 0, f.countOn(t, ctx, f.here), "nothing landed between the guard and the detach's commit")

	close(release)
	require.NoError(t, <-done)
	require.NoError(t, <-created, "the create proceeds once the detach is done")
	assert.Equal(t, 1, f.countOn(t, ctx, f.here))
}

// While a remove or reclone of a checkout is unsettled, no branch workspace of
// it is created there; once the machine has said how it ended, creation
// proceeds. Another machine's checkout is never held.
func TestCheckoutTeardown_HoldsBackWorkspacesUntilSettled(t *testing.T) {
	t.Parallel()
	f := newCheckoutFixture(t)
	ctx := context.Background()

	op, err := f.rows.BeginCheckoutTeardown(ctx, f.pid, f.here, db.CheckoutTeardownReclone, "/clone", nil)
	require.NoError(t, err)
	assert.Equal(t, db.CheckoutTeardownPending, op.State)

	err = f.rows.CreateWorktree(ctx, f.workspace("held", f.here))
	var pending *db.CheckoutTeardownPendingError
	require.ErrorAs(t, err, &pending)
	assert.Equal(t, op.ID, pending.Teardown.ID)
	require.NoError(t, f.rows.CreateWorktree(ctx, f.workspace("other-machine", f.elsewhere)))

	settled, err := f.rows.SettleCheckoutTeardown(ctx, op.ID, db.CheckoutTeardownDone, "")
	require.NoError(t, err)
	assert.Equal(t, db.CheckoutTeardownDone, settled.State)
	require.NotNil(t, settled.SettledAt)
	require.NoError(t, f.rows.CreateWorktree(ctx, f.workspace("after", f.here)))
}

// A retry of a teardown whose outcome is unknown reuses its op, so the
// machine gets the same id and runs it at most once; a different teardown of
// the same checkout waits for the first.
func TestBeginCheckoutTeardown_ARetryReusesThePendingOp(t *testing.T) {
	t.Parallel()
	f := newCheckoutFixture(t)
	ctx := context.Background()

	first, err := f.rows.BeginCheckoutTeardown(ctx, f.pid, f.here, db.CheckoutTeardownRemove, "/clone", nil)
	require.NoError(t, err)
	guardRan := false
	retry, err := f.rows.BeginCheckoutTeardown(ctx, f.pid, f.here, db.CheckoutTeardownRemove, "/clone", func(context.Context) error {
		guardRan = true
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, first.ID, retry.ID)
	assert.False(t, first.Reused)
	assert.True(t, retry.Reused, "the caller must ask the machine before resending a retry")
	assert.False(t, guardRan, "the barrier has held since the first began; nothing new to guard")

	_, err = f.rows.BeginCheckoutTeardown(ctx, f.pid, f.here, db.CheckoutTeardownReclone, "/clone", nil)
	var busy *db.CheckoutTeardownBusyError
	require.ErrorAs(t, err, &busy)
	assert.Equal(t, first.ID, busy.Teardown.ID)

	// Settled, the next teardown is a new op.
	_, err = f.rows.SettleCheckoutTeardown(ctx, first.ID, db.CheckoutTeardownFailed, "permission denied")
	require.NoError(t, err)
	next, err := f.rows.BeginCheckoutTeardown(ctx, f.pid, f.here, db.CheckoutTeardownReclone, "/clone", nil)
	require.NoError(t, err)
	assert.NotEqual(t, first.ID, next.ID)
}

// The guard runs under the exclusive checkout lock, and a refusal records
// nothing.
func TestBeginCheckoutTeardown_AGuardRefusalRecordsNothing(t *testing.T) {
	t.Parallel()
	f := newCheckoutFixture(t)
	ctx := context.Background()
	refused := errors.New("workspaces live there")
	_, err := f.rows.BeginCheckoutTeardown(ctx, f.pid, f.here, db.CheckoutTeardownRemove, "/clone", func(context.Context) error { return refused })
	require.ErrorIs(t, err, refused)
	require.NoError(t, f.rows.CreateWorktree(ctx, f.workspace("free", f.here)), "no op was recorded, so nothing is held")
}

// A remove that is done drops the machine's checkout row in the same step, so
// whichever answer settles it — the reply, a retry's, or a status query —
// leaves the records consistent. A second answer changes nothing.
func TestSettleCheckoutTeardown_ADoneRemoveDropsTheCheckoutRowOnce(t *testing.T) {
	t.Parallel()
	f := newCheckoutFixture(t)
	ctx := context.Background()

	op, err := f.rows.BeginCheckoutTeardown(ctx, f.pid, f.here, db.CheckoutTeardownRemove, "/clone", nil)
	require.NoError(t, err)
	_, err = f.rows.SettleCheckoutTeardown(ctx, op.ID, db.CheckoutTeardownDone, "")
	require.NoError(t, err)

	rows, err := store.ListProjectDaemonsForProject(ctx, f.repo.ORM(), f.pid)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, f.elsewhere, rows[0].DaemonID)

	again, err := f.rows.SettleCheckoutTeardown(ctx, op.ID, db.CheckoutTeardownFailed, "late answer")
	require.NoError(t, err)
	assert.Equal(t, db.CheckoutTeardownDone, again.State, "a settled op keeps its first outcome")
}

// A remove that failed or never ran keeps the row: the checkout is still on
// that disk and the row is its only record.
func TestSettleCheckoutTeardown_AnUnfinishedRemoveKeepsTheRow(t *testing.T) {
	t.Parallel()
	for _, state := range []string{db.CheckoutTeardownFailed, db.CheckoutTeardownNotRun, db.CheckoutTeardownExpired} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			f := newCheckoutFixture(t)
			ctx := context.Background()
			op, err := f.rows.BeginCheckoutTeardown(ctx, f.pid, f.here, db.CheckoutTeardownRemove, "/clone", nil)
			require.NoError(t, err)
			_, err = f.rows.SettleCheckoutTeardown(ctx, op.ID, state, "")
			require.NoError(t, err)
			rows, err := store.ListProjectDaemonsForProject(ctx, f.repo.ORM(), f.pid)
			require.NoError(t, err)
			assert.Len(t, rows, 2)
		})
	}
}
