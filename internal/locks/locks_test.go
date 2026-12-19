// Copyright (c) 2025 Reliant Labs
package locks_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"
)

// fixture is the lock service over a fresh test database.
func fixture(t *testing.T) (*db.TestDB, locks.Service) {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	svc, err := locks.New(locks.Deps{DB: repo.ORM()})
	require.NoError(t, err)
	return repo, svc
}

// A lock service with no database is refused at construction.
func TestNew_RequiresDB(t *testing.T) {
	t.Parallel()
	_, err := locks.New(locks.Deps{DB: nil})
	require.Error(t, err)
}

// newDraft is a saved workflow of userID with no org, the row the org lock's
// tests stamp and re-check.
func newDraft(t *testing.T, repo *db.TestDB, userID string) *core.WorkflowDraft {
	t.Helper()
	now := time.Now().UTC()
	d := &core.WorkflowDraft{
		ID:         uuid.NewString(),
		UserID:     userID,
		Name:       "Org Lock Test",
		Slug:       "org-lock-" + uuid.NewString()[:8],
		Definition: "name: x\napiVersion: v2\n",
		Status:     core.WorkflowDraftStatusDraft,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	require.NoError(t, workflowdraftstest.New(t, repo).CreateWorkflowDraft(context.Background(), d))
	return d
}

// draftOrg is the stored org of draft id.
func draftOrg(t *testing.T, repo *db.TestDB, id string) *string {
	t.Helper()
	d, err := workflowdraftstest.New(t, repo).GetWorkflowDraft(context.Background(), id)
	require.NoError(t, err)
	return d.OrgID
}

// orgLockWaiters is how many of this test database's sessions are queued on
// an advisory lock.
func orgLockWaiters(ctx context.Context, repo *db.TestDB) (int, error) {
	var waiting int
	err := repo.ORM().Bun().NewRaw(`SELECT count(*) FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
		WHERE l.locktype = 'advisory' AND NOT l.granted AND a.datname = current_database()`).Scan(ctx, &waiting)
	return waiting, err
}

// The backfill waits behind a write that holds its user's org lock, and runs
// once the write commits: it never stamps between a write's decision and
// its commit.
func TestAssignUnassignedOrg_WaitsBehindAWriteHoldingTheOrgLock(t *testing.T) {
	repo, svc := fixture(t)
	userID := "user-org-lock-" + uuid.NewString()[:8]
	ctx := context.Background()
	draft := newDraft(t, repo, userID)

	locked, release := make(chan struct{}), make(chan struct{})
	writeDone := make(chan error, 1)
	go func() {
		writeDone <- repo.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
			if err := svc.LockUserOrgs(ctx, userID, store.OrgRead{Table: "workflow_drafts", ID: draft.ID}); err != nil {
				return err
			}
			close(locked)
			<-release
			return nil
		})
	}()
	select {
	case <-locked:
	case err := <-writeDone:
		t.Fatalf("the write ended before it held the lock: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the write never took the org lock")
	}

	var backfilled atomic.Bool
	backfillDone := make(chan error, 1)
	go func() {
		err := store.AssignUnassignedOrg(ctx, repo.ORM(), userID, "acme")
		backfilled.Store(true)
		backfillDone <- err
	}()
	// The backfill is queued on the advisory lock, not stamping.
	require.Eventually(t, func() bool {
		waiting, err := orgLockWaiters(ctx, repo)
		return err == nil && waiting > 0
	}, 10*time.Second, 5*time.Millisecond, "the backfill never queued on the org lock")
	require.False(t, backfilled.Load(), "the backfill ran while a write held the org lock")
	require.Nil(t, draftOrg(t, repo, draft.ID), "stamped under a write's org lock")

	close(release)
	require.NoError(t, <-writeDone)
	require.NoError(t, <-backfillDone)
	got := draftOrg(t, repo, draft.ID)
	require.NotNil(t, got)
	require.Equal(t, "acme", *got, "stamped once the write committed")
}

// LockUserOrgs refuses a decision whose read no longer holds, NULL included.
func TestLockUserOrgs_ComparesEveryReadIsNotDistinctFrom(t *testing.T) {
	repo, svc := fixture(t)
	userID := "user-org-read-" + uuid.NewString()[:8]
	ctx := context.Background()
	draft := newDraft(t, repo, userID)
	acme := "acme"
	check := func(read store.OrgRead) error {
		return repo.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
			return svc.LockUserOrgs(ctx, userID, read)
		})
	}

	require.NoError(t, check(store.OrgRead{Table: "workflow_drafts", ID: draft.ID, Org: nil}), "NULL read, NULL row")
	require.True(t, errors.Is(check(store.OrgRead{Table: "workflow_drafts", ID: draft.ID, Org: &acme}), store.ErrOrgChanged), "acme read, NULL row")
	require.NoError(t, store.AssignUnassignedOrg(ctx, repo.ORM(), userID, acme))
	require.True(t, errors.Is(check(store.OrgRead{Table: "workflow_drafts", ID: draft.ID, Org: nil}), store.ErrOrgChanged), "NULL read, a stamped row")
	require.NoError(t, check(store.OrgRead{Table: "workflow_drafts", ID: draft.ID, Org: &acme}))
	require.True(t, errors.Is(check(store.OrgRead{Table: "workflow_drafts", ID: uuid.NewString()}), store.ErrOrgChanged), "a row that is gone")
}

// The shared org lock is a reader's: two holders of one user's run side by
// side, while the exclusive lock — the backfill's, a move's, every other
// org-sensitive write's — still waits for them, and a shared taker waits for
// it in turn. So a launch (a shared taker) never queues behind the same
// user's other launches, and still never commits across a backfill.
func TestLockUserOrgsShared_SharesWithItselfAndNotWithTheExclusiveLock(t *testing.T) {
	repo, svc := fixture(t)
	userID := "user-org-shared-" + uuid.NewString()[:8]
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// hold takes the lock (shared or not) in a transaction of its own and
	// keeps it until release is closed.
	hold := func(shared bool) (held chan struct{}, release chan struct{}, done chan error) {
		held, release, done = make(chan struct{}), make(chan struct{}), make(chan error, 1)
		go func() {
			done <- repo.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
				lock := svc.LockUserOrgs
				if shared {
					lock = svc.LockUserOrgsShared
				}
				if err := lock(ctx, userID); err != nil {
					return err
				}
				close(held)
				<-release
				return nil
			})
		}()
		return held, release, done
	}
	awaitHeld := func(held chan struct{}, done chan error, what string) {
		t.Helper()
		select {
		case <-held:
		case err := <-done:
			t.Fatalf("%s ended before it held the lock: %v", what, err)
		case <-ctx.Done():
			t.Fatalf("%s never took the org lock", what)
		}
	}
	awaitQueued := func(what string) {
		t.Helper()
		require.Eventually(t, func() bool {
			waiting, err := orgLockWaiters(ctx, repo)
			return err == nil && waiting > 0
		}, 10*time.Second, 5*time.Millisecond, "%s never queued on the org lock", what)
	}

	firstHeld, firstRelease, firstDone := hold(true)
	awaitHeld(firstHeld, firstDone, "the first shared holder")
	secondHeld, secondRelease, secondDone := hold(true)
	awaitHeld(secondHeld, secondDone, "a second shared holder, beside the first")

	exclusiveHeld, exclusiveRelease, exclusiveDone := hold(false)
	awaitQueued("the exclusive taker, behind two shared holders")
	close(firstRelease)
	require.NoError(t, <-firstDone)
	select {
	case <-exclusiveHeld:
		t.Fatal("the exclusive lock was granted while a shared holder still held it")
	default:
	}
	close(secondRelease)
	require.NoError(t, <-secondDone)
	awaitHeld(exclusiveHeld, exclusiveDone, "the exclusive taker, once the shared holders committed")

	lateHeld, lateRelease, lateDone := hold(true)
	awaitQueued("a shared taker, behind the exclusive holder")
	select {
	case <-lateHeld:
		t.Fatal("the shared lock was granted while the exclusive holder held it")
	default:
	}
	close(exclusiveRelease)
	require.NoError(t, <-exclusiveDone)
	awaitHeld(lateHeld, lateDone, "the shared taker, once the exclusive holder committed")
	close(lateRelease)
	require.NoError(t, <-lateDone)
}

// The run-control lock must exclude a second holder for the SAME chat — that
// is the whole point — and must not couple unrelated chats, or one slow pause
// would stall every send in the system.
func TestLockChatRunControl_SerializesOneChatOnly(t *testing.T) {
	t.Parallel()
	repo, svc := fixture(t)
	ctx := context.Background()

	release, err := svc.LockChatRunControl(ctx, "chat-a")
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	t.Cleanup(release)

	otherChat, err := svc.LockChatRunControl(ctx, "chat-b")
	if err != nil {
		t.Fatalf("a different chat must not wait: %v", err)
	}
	otherChat()

	acquired := make(chan func(), 1)
	go func() {
		second, err := svc.LockChatRunControl(ctx, "chat-a")
		if err != nil {
			t.Errorf("second acquire: %v", err)
			close(acquired)
			return
		}
		acquired <- second
	}()

	require.Eventually(t, func() bool {
		waiting, err := orgLockWaiters(ctx, repo)
		return err == nil && waiting > 0
	}, 10*time.Second, 5*time.Millisecond, "the second acquisition never queued on the run-control lock")
	select {
	case <-acquired:
		t.Fatal("a second holder for the same chat got the lock while the first still held it")
	default:
	}

	release()
	release() // idempotent: a deferred release after an early one must be harmless

	select {
	case second, ok := <-acquired:
		if ok {
			second()
		}
	case <-time.After(10 * time.Second):
		t.Fatal("releasing the lock did not let the waiter in")
	}
}

// A request that goes away while waiting for the run-control lock must stop
// waiting, not hold a pooled connection until the holder finishes.
func TestLockChatRunControl_CancelledWaitGivesUp(t *testing.T) {
	t.Parallel()
	_, svc := fixture(t)

	release, err := svc.LockChatRunControl(context.Background(), "chat-a")
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	t.Cleanup(release)

	waitCtx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := svc.LockChatRunControl(waitCtx, "chat-a"); err == nil {
		t.Fatal("a cancelled wait must return an error, not the lock")
	}
}

// The provider-key lock serializes one user's provider across holders and
// leaves another provider, or another user, alone; its release is
// idempotent and lets the waiter in.
func TestLockProviderKey_SerializesOneUserProviderOnly(t *testing.T) {
	t.Parallel()
	repo, svc := fixture(t)
	ctx := context.Background()

	release, err := svc.LockProviderKey(ctx, "user-a", "reliant")
	require.NoError(t, err)
	t.Cleanup(release)

	for _, other := range [][2]string{{"user-a", "anthropic"}, {"user-b", "reliant"}} {
		r, err := svc.LockProviderKey(ctx, other[0], other[1])
		require.NoError(t, err, "%s/%s must not wait", other[0], other[1])
		r()
	}

	acquired := make(chan func(), 1)
	go func() {
		second, err := svc.LockProviderKey(ctx, "user-a", "reliant")
		if err != nil {
			t.Errorf("second acquire: %v", err)
			close(acquired)
			return
		}
		acquired <- second
	}()
	require.Eventually(t, func() bool {
		waiting, err := orgLockWaiters(ctx, repo)
		return err == nil && waiting > 0
	}, 10*time.Second, 5*time.Millisecond, "the second acquisition never queued on the provider-key lock")
	select {
	case <-acquired:
		t.Fatal("a second holder for the same user and provider got the lock while the first still held it")
	default:
	}

	release()
	release()
	select {
	case second, ok := <-acquired:
		if ok {
			second()
		}
	case <-time.After(10 * time.Second):
		t.Fatal("releasing the lock did not let the waiter in")
	}
}

// The run-control lock refuses to be taken inside a transaction: the lock
// would be released at THAT transaction's commit.
func TestLockChatRunControl_RefusedInsideATransaction(t *testing.T) {
	t.Parallel()
	repo, svc := fixture(t)
	err := repo.ORM().RunTx(context.Background(), orm.ReadCommitted, func(ctx context.Context) error {
		_, err := svc.LockChatRunControl(ctx, "chat-a")
		return err
	})
	require.ErrorIs(t, err, store.ErrRunControlInTx)
}
