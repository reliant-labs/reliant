// Copyright (c) 2025 Reliant Labs
package chatupdates

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// refetchFunc is a UserRefetcher that is one function of the user told.
type refetchFunc func(ctx context.Context, userID string) error

func (f refetchFunc) EmitUserRefetch(ctx context.Context, userID string, _ core.RefetchType, _ core.RefetchOpts) error {
	return f(ctx, userID)
}

// However many changes one call announces, and whether or not the stuck send
// notices its context ending (a publish to NATS does not), the call waits for
// one budget and starts no further send.
func TestWithInboxBudget_OneCallWaitsForOneBudgetInAll(t *testing.T) {
	t.Parallel()
	for name, ignoresContext := range map[string]bool{"until its context ends": false, "past its context's end": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				defer close(release)
				var sends atomic.Int32
				stuck := refetchFunc(func(ctx context.Context, _ string) error {
					sends.Add(1)
					if ignoresContext {
						<-release
						return nil
					}
					<-ctx.Done()
					return ctx.Err()
				})
				ctx := WithInboxBudget(context.Background())
				start := time.Now()
				for range 56 {
					AnnounceInbox(WithInboxBudget(ctx), stuck, "user", "test", "item")
				}
				// The bubble's clock: exact, and no real time passes.
				require.Equal(t, inboxAnnounceBudget, time.Since(start))
				require.EqualValues(t, 1, sends.Load())
			})
		})
	}
}

// The budget is time spent announcing: a long call whose sends are quick
// announces to its end.
func TestWithInboxBudget_ALongCallKeepsAnnouncing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var sends atomic.Int32
		quick := refetchFunc(func(context.Context, string) error { sends.Add(1); return nil })
		ctx := WithInboxBudget(context.Background())
		for range 5 {
			AnnounceInbox(ctx, quick, "user", "test", "item")
			time.Sleep(inboxAnnounceBudget) // the call's other work, on the bubble's clock
		}
		require.EqualValues(t, 5, sends.Load())
	})
}

// A transaction whose announcements all hang has committed all the same, and
// only the first of them is waited for.
func TestAnnounceInbox_StuckSendsLeaveTheTransactionCommitted(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	var sends atomic.Int32
	stuck := refetchFunc(func(ctx context.Context, _ string) error {
		sends.Add(1)
		<-ctx.Done()
		return ctx.Err()
	})
	// A budget of a moment: the test waits it out for real.
	ctx := context.WithValue(context.Background(), inboxBudgetKey{}, &inboxBudget{left: 10 * time.Millisecond})
	ids := []string{"a", "b", "c"}
	require.NoError(t, repo.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		for _, id := range ids {
			require.NoError(t, store.DismissInboxItems(ctx, repo.ORM(), "test-user", []string{id}, time.Now()))
			AnnounceInbox(ctx, stuck, "test-user", "test", id)
		}
		require.Zero(t, sends.Load(), "sent before the commit")
		return nil
	}))
	require.EqualValues(t, 1, sends.Load())
	dismissed, err := store.ListDismissedInboxItemIDs(context.Background(), repo.ORM(), "test-user", ids)
	require.NoError(t, err)
	require.Len(t, dismissed, len(ids))
}

// Under MergeInbox a transaction tells each user once, trying again after a
// send that failed; without it, once per change.
func TestMergeInbox_TellsEachUserOnce(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	announce := func(merge bool, failures int) map[string]int {
		told := map[string]int{}
		updates := refetchFunc(func(_ context.Context, userID string) error {
			if failures > 0 {
				failures--
				return errors.New("no")
			}
			told[userID]++
			return nil
		})
		require.NoError(t, repo.RunTx(context.Background(), orm.ReadCommitted, func(ctx context.Context) error {
			if merge {
				ctx = MergeInbox(ctx)
			}
			for _, user := range []string{"ann", "ann", "bob", "ann"} {
				AnnounceInbox(ctx, updates, user, "test", "item")
			}
			return nil
		}))
		return told
	}
	require.Equal(t, map[string]int{"ann": 1, "bob": 1}, announce(true, 0))
	require.Equal(t, map[string]int{"ann": 1, "bob": 1}, announce(true, 1), "the first send failed")
	require.Equal(t, map[string]int{"ann": 3, "bob": 1}, announce(false, 0))
}

// The send runs off the caller's goroutine, where a panic would end the process.
func TestAnnounceInbox_APanickingSendIsAFailedOne(t *testing.T) {
	t.Parallel()
	AnnounceInbox(context.Background(), refetchFunc(func(context.Context, string) error { panic("boom") }), "user", "test", "item")
}
