// Copyright (c) 2025 Reliant Labs
package chatupdates

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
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
				ctx, done := WithInboxBudget(context.Background())
				defer done()
				start := time.Now()
				for range 56 {
					nested, nestedDone := WithInboxBudget(ctx)
					AnnounceInbox(nested, stuck, "user", "test", "item")
					nestedDone()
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
		ctx, done := WithInboxBudget(context.Background())
		defer done()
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
	// The test waits this budget out for real, so it is short, but long enough
	// for the first send to start on a busy machine.
	ctx := context.WithValue(context.Background(), inboxBudgetKey{}, &inboxBudget{left: time.Second, each: inboxAnnounceBudget})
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

// inboxSends is a UserRefetcher for a bubble's clock: a user whose name starts
// with "stuck" holds the send until its context ends, any other takes takes.
type inboxSends struct {
	takes time.Duration

	mu    sync.Mutex
	tried map[string]int
	told  map[string]int
}

func newInboxSends(takes time.Duration) *inboxSends {
	return &inboxSends{takes: takes, tried: map[string]int{}, told: map[string]int{}}
}

func (s *inboxSends) EmitUserRefetch(ctx context.Context, userID string, _ core.RefetchType, _ core.RefetchOpts) error {
	s.mu.Lock()
	s.tried[userID]++
	s.mu.Unlock()
	if strings.HasPrefix(userID, "stuck") {
		<-ctx.Done()
		return ctx.Err()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(s.takes):
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.told[userID]++
	return nil
}

// One stuck user costs a pass one send's limit, however many of the pass's
// changes are theirs, and everybody else is told.
func TestInboxPassBudgets_OneStuckUserDoesNotCostTheOthers(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		budget func(context.Context) (context.Context, func())
		others int
		stuck  time.Duration // what the stuck user costs
	}{
		"pass":        {WithInboxPassBudget, 200, inboxAnnounceBudget},
		"locked pass": {WithInboxLockedPassBudget, 10, inboxLockedAnnounceBudget},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				sends := newInboxSends(100 * time.Millisecond)
				ctx, done := tc.budget(context.Background())
				defer done()
				start := time.Now()
				for i := range tc.others {
					AnnounceInbox(ctx, sends, "stuck", "test", "item")
					AnnounceInbox(ctx, sends, fmt.Sprintf("user-%d", i), "test", "item")
				}
				require.Equal(t, tc.stuck+time.Duration(tc.others)*sends.takes, time.Since(start))
				synctest.Wait() // the send left behind has returned
				require.Equal(t, 1, sends.tried["stuck"])
				require.Len(t, sends.told, tc.others)
			})
		})
	}
}

// When every user is stuck, a pass still ends its announcements within its
// budget; once it is cancelled, within a call's.
func TestInboxPassBudgets_BoundThePass(t *testing.T) {
	t.Parallel()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for name, tc := range map[string]struct {
		ctx    context.Context
		budget func(context.Context) (context.Context, func())
		want   time.Duration
		tried  int
	}{
		"pass":           {context.Background(), WithInboxPassBudget, inboxPassBudget, 15},
		"locked pass":    {context.Background(), WithInboxLockedPassBudget, inboxAnnounceBudget, 4},
		"cancelled pass": {cancelled, WithInboxPassBudget, inboxAnnounceBudget, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				sends := newInboxSends(0)
				ctx, done := tc.budget(tc.ctx)
				defer done()
				start := time.Now()
				for i := range 100 {
					AnnounceInbox(ctx, sends, fmt.Sprintf("stuck-%d", i), "test", "item")
				}
				require.Equal(t, tc.want, time.Since(start))
				synctest.Wait() // the sends left behind have returned
				require.Len(t, sends.tried, tc.tried)
			})
		})
	}
}

// Cancelling during a send must count the rest of that send against the
// cancellation budget, not grant another full budget to the next send.
func TestInboxPassBudget_CancelDuringActiveSend(t *testing.T) {
	t.Parallel()
	for _, delay := range []time.Duration{100 * time.Millisecond, 1900 * time.Millisecond} {
		t.Run(delay.String(), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				parent, cancel := context.WithCancel(context.Background())
				defer cancel()
				ctx, done := WithInboxPassBudget(parent)
				defer done()
				release := make(chan struct{})
				defer close(release)
				started := make(chan struct{}, 1)
				var sends atomic.Int32
				stuck := refetchFunc(func(context.Context, string) error {
					if sends.Add(1) == 1 {
						started <- struct{}{}
					}
					<-release // like a publish that ignores cancellation
					return nil
				})
				go func() {
					<-started
					time.Sleep(delay) // on the bubble's clock, during the first send
					cancel()
				}()
				start := time.Now()
				for i := range 100 {
					AnnounceInbox(ctx, stuck, fmt.Sprintf("user-%d", i), "test", "item")
				}
				require.Equal(t, delay+inboxAnnounceBudget, time.Since(start))
				require.EqualValues(t, 2, sends.Load())
			})
		})
	}
}

// A pass's workers announce side by side: one's stuck send does not hold up
// another's, and time they spend together counts once.
func TestInboxPassBudget_ConcurrentAnnouncementsDoNotWaitForEachOther(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		sends := newInboxSends(100 * time.Millisecond)
		ctx, done := WithInboxPassBudget(context.Background())
		defer done()
		var (
			wg   sync.WaitGroup
			took [8]time.Duration
		)
		start := time.Now()
		for i := range took {
			user := fmt.Sprintf("user-%d", i)
			if i == 0 {
				user = "stuck"
			}
			wg.Go(func() {
				AnnounceInbox(ctx, sends, user, "test", "item")
				took[i] = time.Since(start)
			})
		}
		wg.Wait()
		require.Equal(t, inboxAnnounceBudget, took[0])
		for i := 1; i < len(took); i++ {
			require.Equal(t, sends.takes, took[i])
		}
		budget := ctx.Value(inboxBudgetKey{}).(*inboxBudget)
		require.Equal(t, inboxPassBudget-inboxAnnounceBudget, budget.left)
	})
}

// Work a call leaves running is not cut off by what the call spent: each of
// its announcements has a limit of its own, as without a budget.
func TestWithInboxBudget_WorkLeftRunningKeepsAnnouncing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		sends := newInboxSends(100 * time.Millisecond)
		ctx, done := WithInboxBudget(context.Background())
		AnnounceInbox(ctx, sends, "stuck", "test", "item")
		done()
		AnnounceInbox(ctx, sends, "user", "test", "item")
		require.Equal(t, 1, sends.told["user"])
		start := time.Now()
		AnnounceInbox(ctx, sends, "stuck", "test", "item")
		require.Equal(t, inboxAnnounceBudget, time.Since(start))
	})
}

// A call or pass that skips announcements says so once, with how many; one
// that sends them all says nothing. Not parallel: it reads the process's log.
func TestInboxBudgets_LogOneWarningWithTheNumberSkipped(t *testing.T) {
	for name, tc := range map[string]struct {
		budget func(context.Context) (context.Context, func())
		users  []string
		want   string // the warning's counts, "" for no warning
	}{
		"call, budget spent":        {WithInboxBudget, []string{"stuck", "ann", "bob", "ann"}, "skipped=3 stuck_users=1"},
		"pass, a stuck user":        {WithInboxPassBudget, []string{"stuck", "ann", "stuck", "bob", "stuck"}, "skipped=2 stuck_users=1"},
		"locked pass, a stuck user": {WithInboxLockedPassBudget, []string{"stuck", "ann", "stuck"}, "skipped=1 stuck_users=1"},
		"all sent":                  {WithInboxPassBudget, []string{"ann", "bob", "ann"}, ""},
		"none skipped":              {WithInboxPassBudget, []string{"ann", "stuck"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
			t.Cleanup(func() { slog.SetDefault(prev) })
			synctest.Test(t, func(t *testing.T) {
				sends := newInboxSends(100 * time.Millisecond)
				ctx, done := tc.budget(context.Background())
				for _, user := range tc.users {
					nested, nestedDone := WithInboxBudget(ctx)
					AnnounceInbox(nested, sends, user, "test", "item")
					nestedDone()
				}
				require.NotContains(t, logs.String(), "level=WARN", "logged before the end")
				done()
				done()
			})
			if tc.want == "" {
				require.NotContains(t, logs.String(), "level=WARN")
				return
			}
			require.Equal(t, 1, strings.Count(logs.String(), "level=WARN"), logs.String())
			require.Contains(t, logs.String(), tc.want)
		})
	}
}
