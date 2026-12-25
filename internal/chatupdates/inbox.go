// Copyright (c) 2025 Reliant Labs
package chatupdates

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
)

// inboxAnnounceBudget bounds how long a caller waits for its announcements:
// all of them together under WithInboxBudget, each one without it. The change
// they report has committed, and the caller may be ending (a request answered,
// an activity finishing), so they run without the caller's cancellation and
// with this bound instead. It is short: a dismissal or a launch is never held
// up longer for an event its clients can do without.
const inboxAnnounceBudget = 2 * time.Second

// inboxBudget is what is left of one call's inboxAnnounceBudget. It counts the
// time spent announcing, not the time since the first announcement, so a long
// call keeps announcing while its announcements are quick.
type inboxBudget struct {
	mu   sync.Mutex
	left time.Duration
}

type inboxBudgetKey struct{}

// WithInboxBudget makes every announcement under ctx share one
// inboxAnnounceBudget: once it is spent the rest are not sent. A nested call
// shares the outer one's. A transaction's announcements run on the context
// RunTx was given, so the budget must be on that one.
func WithInboxBudget(ctx context.Context) context.Context {
	if ctx.Value(inboxBudgetKey{}) != nil {
		return ctx
	}
	return context.WithValue(ctx, inboxBudgetKey{}, &inboxBudget{left: inboxAnnounceBudget})
}

// spend runs announce with what is left, and reports false when nothing is.
// The lock is held across it, so concurrent announcements cannot each spend
// the same remainder.
func (b *inboxBudget) spend(announce func(limit time.Duration)) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.left <= 0 {
		return false
	}
	start := time.Now()
	announce(b.left)
	b.left -= time.Since(start)
	return true
}

type inboxMergeKey struct{}

// MergeInbox, called on the context of a transaction, makes that transaction's
// announcements tell each user once: they all run after the one commit, so the
// first already covers every change. Call it inside RunTx's function, so each
// attempt starts afresh, and not around writes that commit on their own.
func MergeInbox(txCtx context.Context) context.Context {
	return context.WithValue(txCtx, inboxMergeKey{}, &sync.Map{})
}

// UserRefetcher tells a user's clients to re-read data. Service satisfies it.
type UserRefetcher interface {
	EmitUserRefetch(ctx context.Context, userID string, refetchType core.RefetchType, opts core.RefetchOpts) error
}

// AnnounceInbox tells userID's clients that their Inbox gained or lost an
// item: kind names what changed and id the row it is about, for the log.
//
// It is always written after the change commits, never in its transaction
// (inside one it waits for the OUTERMOST commit, and a rollback sends
// nothing). The write takes the user's sequence counter, which an activity
// event takes BEFORE the key share its foreign keys need on the chat's project
// and worktree. A change that already holds the worktree's row, or a trigger's
// (which a project's deletion waits for while it holds the project's), would
// close that cycle and deadlock.
//
// Best effort: the change stands whatever happens here, so a failure is logged
// and not returned. A nil updates announces nothing.
func AnnounceInbox(ctx context.Context, updates UserRefetcher, userID, kind, id string) {
	AnnounceInboxOf(ctx, updates, kind, id, func(context.Context) (string, error) { return userID, nil })
}

// AnnounceInboxOf is AnnounceInbox for a caller that has to read whose Inbox
// moved, or whether one did ("" announces nothing). owner runs after the
// commit too: a read that fails inside the change's transaction would abort it.
func AnnounceInboxOf(ctx context.Context, updates UserRefetcher, kind, id string, owner func(ctx context.Context) (userID string, err error)) {
	if updates == nil {
		return
	}
	// told is whom this transaction's announcements have reached (MergeInbox).
	told, _ := ctx.Value(inboxMergeKey{}).(*sync.Map)
	if told == nil || !orm.InTx(ctx) {
		told = &sync.Map{}
	}
	send := func(ctx context.Context) {
		budget, _ := ctx.Value(inboxBudgetKey{}).(*inboxBudget)
		if budget == nil {
			budget = &inboxBudget{left: inboxAnnounceBudget}
		}
		sent := budget.spend(func(limit time.Duration) {
			if err := announceWithin(ctx, limit, updates, told, owner); err != nil {
				logging.ErrorContext(ctx, "[Inbox] A change was not announced; clients see it at their next read",
					"kind", kind, "id", id, "error", err)
			}
		})
		if !sent {
			// The announcement that spent the budget logged why.
			logging.DebugContext(ctx, "[Inbox] A change was not announced: its call's announcements took too long", "kind", kind, "id", id)
		}
	}
	if !orm.InTx(ctx) {
		send(ctx)
		return
	}
	if err := orm.AfterCommit(ctx, send); err != nil {
		logging.ErrorContext(ctx, "[Inbox] A change could not be queued for its announcement", "kind", kind, "id", id, "error", err)
	}
}

// announceWithin tells owner's clients, unless told says they know, and gives
// up after limit. It does not rely on the send noticing: publishing to NATS
// takes no context, and waits behind a connection whose socket is stuck. Such
// a send is left behind to finish or fail on its own.
func announceWithin(ctx context.Context, limit time.Duration, updates UserRefetcher, told *sync.Map, owner func(ctx context.Context) (string, error)) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), limit)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		// Off the caller's goroutine, so its recovery does not cover this.
		defer func() {
			if r := recover(); r != nil {
				done <- fmt.Errorf("announcing panicked: %v", r)
			}
		}()
		userID, err := owner(ctx)
		if err != nil || userID == "" {
			done <- err
			return
		}
		if _, known := told.Load(userID); known {
			done <- nil
			return
		}
		if err = updates.EmitUserRefetch(ctx, userID, core.RefetchInbox, core.RefetchOpts{}); err != nil {
			done <- fmt.Errorf("tell user %s: %w", userID, err)
			return
		}
		told.Store(userID, true)
		done <- nil
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
