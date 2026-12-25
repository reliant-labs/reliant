// Copyright (c) 2025 Reliant Labs
package chatupdates

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
)

// How long announcements may take. The change they report has committed, and
// the caller may be ending (a request answered, an activity finishing), so
// they run without the caller's cancellation and with these bounds instead.
const (
	// inboxAnnounceBudget bounds one announcement, and all of one call's
	// together (WithInboxBudget). It is short: a dismissal or a launch is
	// never held up longer for an event its clients can do without.
	inboxAnnounceBudget = 2 * time.Second
	// inboxPassBudget bounds all of one background pass's announcements
	// (WithInboxPassBudget), which nobody waits for.
	inboxPassBudget = 30 * time.Second
	// inboxLockedAnnounceBudget bounds one announcement of a pass that holds
	// rows others wait for (WithInboxLockedPassBudget).
	inboxLockedAnnounceBudget = 500 * time.Millisecond
)

// inboxBudget is what one call or pass may still spend announcing. It counts
// the time in which at least one announcement runs, not the time since the
// first, so a long call keeps announcing while its announcements are quick.
// Concurrent announcements do not wait for each other: a sweep's worker must
// not sit behind another's stuck send while its own authorization runs out.
type inboxBudget struct {
	each       time.Duration // one announcement's limit
	cancelled  func() bool   // whether the call or pass itself was cancelled
	clamped    bool
	stopCancel func() bool

	mu      sync.Mutex
	left    time.Duration // as of since
	since   time.Time
	sending int
	// stuck is the users a send ran out of time for: they are not tried again,
	// so one of them costs the others one send's limit and no more.
	stuck   map[string]bool
	skipped int
	ended   bool
}

type inboxBudgetKey struct{}

// WithInboxBudget makes every announcement under ctx share one
// inboxAnnounceBudget: once it is spent the rest are not sent. It is for a call
// somebody waits for. Call done when the call ends: it logs once how many
// announcements were skipped. Work the call leaves running keeps announcing
// after that, each announcement with a limit of its own.
//
// A nested call or pass shares the outer one's budget. A transaction's
// announcements run on the context RunTx was given, so the budget must be on
// that one.
func WithInboxBudget(ctx context.Context) (_ context.Context, done func()) {
	return withInboxBudget(ctx, inboxAnnounceBudget, inboxAnnounceBudget)
}

// WithInboxPassBudget is WithInboxBudget for a background pass that changes
// many users' items and holds nothing anybody waits for: inboxPassBudget in
// all, so a pass with many changes announces them. Once the pass is cancelled
// (the process is ending) a call's budget is all it has left.
func WithInboxPassBudget(ctx context.Context) (_ context.Context, done func()) {
	return withInboxBudget(ctx, inboxPassBudget, inboxAnnounceBudget)
}

// WithInboxLockedPassBudget is WithInboxPassBudget for a pass that announces
// while it holds locks others wait for: a call's budget in all, and a short
// limit for each, so a stuck user leaves most of it to the others.
func WithInboxLockedPassBudget(ctx context.Context) (_ context.Context, done func()) {
	return withInboxBudget(ctx, inboxAnnounceBudget, inboxLockedAnnounceBudget)
}

func withInboxBudget(ctx context.Context, total, each time.Duration) (context.Context, func()) {
	if outer, _ := ctx.Value(inboxBudgetKey{}).(*inboxBudget); outer != nil && !outer.over() {
		return ctx, func() {}
	}
	b := &inboxBudget{left: total, each: each, cancelled: func() bool { return ctx.Err() != nil }}
	b.stopCancel = context.AfterFunc(ctx, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.count()
		b.clampCancelled()
	})
	return context.WithValue(ctx, inboxBudgetKey{}, b), func() { b.end(ctx) }
}

func (b *inboxBudget) over() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ended
}

// end closes the budget and logs what it kept from being sent.
func (b *inboxBudget) end(ctx context.Context) {
	b.mu.Lock()
	skipped, stuck := b.skipped, len(b.stuck)
	b.skipped, b.ended = 0, true
	b.mu.Unlock()
	if b.stopCancel != nil {
		b.stopCancel()
	}
	if skipped > 0 {
		// The announcements that ran out of time are not among them: each
		// logged its own error.
		logging.WarnContext(ctx, "[Inbox] Changes were skipped: announcing took too long; clients see them at their next read",
			"skipped", skipped, "stuck_users", stuck)
	}
}

// count takes the time spent since the last count off what is left. Callers
// hold mu.
func (b *inboxBudget) count() {
	now := time.Now()
	if b.sending > 0 {
		b.left -= now.Sub(b.since)
	}
	b.since = now
}

// clampCancelled is applied once, at cancellation, so later announcements do
// not regain time already spent after cancellation. Callers hold mu.
func (b *inboxBudget) clampCancelled() {
	if !b.ended && !b.clamped {
		b.left = min(b.left, inboxAnnounceBudget)
		b.clamped = true
	}
}

// observeCancellation also covers an already-cancelled context and a callback
// still waiting to run. Clamp before counting in that case: none of the active
// interval may be granted back just because observing cancellation was delayed.
func (b *inboxBudget) observeCancellation() {
	if b.cancelled != nil && b.cancelled() {
		b.clampCancelled()
	}
}

// start begins one announcement and returns its limit, or counts it as skipped
// and returns 0. Every start that returns a limit needs a stop.
func (b *inboxBudget) start() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.observeCancellation()
	b.count()
	limit := inboxAnnounceBudget
	if !b.ended {
		if b.left <= 0 {
			b.skipped++
			return 0
		}
		limit = min(b.each, b.left)
	}
	b.sending++
	return limit
}

func (b *inboxBudget) stop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.observeCancellation()
	b.count()
	b.sending--
}

// skips reports, and counts, that userID is not tried again.
func (b *inboxBudget) skips(userID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ended || !b.stuck[userID] {
		return false
	}
	b.skipped++
	return true
}

func (b *inboxBudget) markStuck(userID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stuck == nil {
		b.stuck = map[string]bool{}
	}
	b.stuck[userID] = true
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
			budget = &inboxBudget{left: inboxAnnounceBudget, each: inboxAnnounceBudget}
		}
		limit := budget.start()
		if limit <= 0 {
			return // counted: the end of the call or pass logs how many
		}
		defer budget.stop()
		if err := announceWithin(ctx, limit, budget, updates, told, owner); err != nil {
			logging.ErrorContext(ctx, "[Inbox] A change was not announced; clients see it at their next read",
				"kind", kind, "id", id, "error", err)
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

// announceWithin tells owner's clients, unless told says they know or budget
// that they are stuck, and gives up after limit. It does not rely on the send
// noticing: publishing to NATS takes no context, and waits behind a connection
// whose socket is stuck. Such a send is left behind to finish or fail on its
// own.
func announceWithin(ctx context.Context, limit time.Duration, budget *inboxBudget, updates UserRefetcher, told *sync.Map, owner func(ctx context.Context) (string, error)) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), limit)
	defer cancel()
	// telling is the user being told, once that is known.
	var telling atomic.Pointer[string]
	done := make(chan error, 1)
	go func() {
		// Off the caller's goroutine, so its recovery does not cover this.
		defer func() {
			if r := recover(); r != nil {
				done <- fmt.Errorf("announcing panicked: %v", r)
			}
		}()
		userID, err := owner(ctx)
		if err == nil {
			err = ctx.Err() // too late: the caller has gone on
		}
		if err != nil || userID == "" {
			done <- err
			return
		}
		if _, known := told.Load(userID); known || budget.skips(userID) {
			done <- nil
			return
		}
		telling.Store(&userID)
		if err = updates.EmitUserRefetch(ctx, userID, core.RefetchInbox, core.RefetchOpts{}); err == nil {
			told.Store(userID, true)
		}
		done <- err
	}()
	var err error
	select {
	case err = <-done:
	case <-ctx.Done():
		err = ctx.Err()
	}
	userID := telling.Load()
	if err == nil || userID == nil {
		return err
	}
	if ctx.Err() != nil {
		budget.markStuck(*userID)
	}
	return fmt.Errorf("tell user %s: %w", *userID, err)
}
