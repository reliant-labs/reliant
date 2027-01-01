// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// The machine registry: the daemons rows and their attachment leases. Every
// area that places work on a machine, shows a machine or registers one (the
// daemon gateway's connect and fingerprint paths, the machine registry, the
// inbox, the worktree sweep, the local-model driver, routing) names these in
// its store role, so they ride with the by-id reads rather than in a role of
// their own. Each runs on the ctx it is given, so a write inside a RunTx joins
// that transaction, and each keeps the guards of the repository method it
// replaces: a missing id fails before any query.

// UpsertDaemon registers a machine, or refreshes the registration of one its
// user already owns (store.UpsertDaemonRegistration). A row of another user is
// db.ErrDaemonOwnedByAnotherUser, and an unbound write to a row reserved for
// daemon-bound credentials is db.ErrDaemonRequiresBoundToken; neither writes
// anything.
func (r Reads) UpsertDaemon(ctx context.Context, daemon *core.Daemon) error {
	if r.daemons == nil {
		return ErrNoDatabase
	}
	if daemon == nil {
		return fmt.Errorf("daemon cannot be nil")
	}
	if daemon.ID == "" {
		return fmt.Errorf("daemon ID cannot be empty")
	}
	if daemon.UserID == "" {
		return fmt.Errorf("daemon user ID cannot be empty")
	}
	now := time.Now().UTC()
	createdAt := daemon.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	}
	wrote, err := r.daemons.UpsertDaemonRegistration(ctx, daemon, createdAt, now)
	if err != nil {
		return fmt.Errorf("failed to upsert daemon %s: %w", daemon.ID, err)
	}
	// The conflict branch only fires for the row's own owner, and for an
	// unbound write only on a row not reserved for bound credentials, so
	// either refusal writes nothing — in a single statement, with no
	// read-then-write window. The read below only names which refusal it
	// was; it decides nothing.
	if !wrote {
		if existing, getErr := r.daemons.GetDaemon(ctx, daemon.ID); getErr == nil &&
			existing.UserID == daemon.UserID && existing.RequiresBoundToken && !daemon.RequiresBoundToken {
			return fmt.Errorf("%w: daemon %s", db.ErrDaemonRequiresBoundToken, daemon.ID)
		}
		return fmt.Errorf("%w: daemon %s", db.ErrDaemonOwnedByAnotherUser, daemon.ID)
	}
	return nil
}

// ApplyDaemonLifecycle mirrors one control-plane lifecycle event onto an
// existing daemons row.
//
// The WHERE clause is the whole point: last_status_changed_at is compared, not
// just written. Lifecycle events travel on plain NATS, which is newest-wins
// with no redelivery and no ordering guarantee, so a delayed "provisioning"
// can arrive after the "ready" that superseded it. Dropping it in SQL means
// the guard holds across every replica and every retry, not only within one
// consumer goroutine.
func (r Reads) ApplyDaemonLifecycle(ctx context.Context, lc core.DaemonLifecycleUpdate) (bool, error) {
	if r.daemons == nil {
		return false, ErrNoDatabase
	}
	if lc.DaemonID == "" {
		return false, fmt.Errorf("daemon ID cannot be empty")
	}
	if lc.ChangedAt.IsZero() {
		return false, fmt.Errorf("lifecycle changed_at cannot be zero")
	}
	applied, err := r.daemons.ApplyDaemonLifecycle(ctx, lc)
	if err != nil {
		return false, fmt.Errorf("failed to apply daemon lifecycle for %s: %w", lc.DaemonID, err)
	}
	return applied, nil
}

// ListDaemonsByUserID lists the user's machines.
func (r Reads) ListDaemonsByUserID(ctx context.Context, userID string) ([]*core.Daemon, error) {
	if r.daemons == nil {
		return nil, ErrNoDatabase
	}
	if userID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	daemons, err := r.daemons.ListDaemonsByUserID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to list daemons for user %s: %w", userID, err)
	}
	return daemons, nil
}

// ListDaemonsByMachineFingerprint returns the user's daemons that last
// registered with fingerprint (store.ListDaemonsByMachineFingerprint).
func (r Reads) ListDaemonsByMachineFingerprint(ctx context.Context, userID, fingerprint string) ([]*core.Daemon, error) {
	if r.daemons == nil {
		return nil, ErrNoDatabase
	}
	if userID == "" || fingerprint == "" {
		return nil, fmt.Errorf("user ID and fingerprint cannot be empty")
	}
	daemons, err := r.daemons.ListDaemonsByMachineFingerprint(ctx, userID, fingerprint)
	if err != nil {
		return nil, fmt.Errorf("failed to list daemons by machine fingerprint for user %s: %w", userID, err)
	}
	return daemons, nil
}

// ListDaemonLocalModels returns the stored local model inventory of every
// daemon the user owns that has published one, keyed by daemon ID. Liveness is
// NOT considered here; callers gate on the daemon being online before offering
// a model for use.
func (r Reads) ListDaemonLocalModels(ctx context.Context, userID string) (map[string]string, error) {
	if r.daemons == nil {
		return nil, ErrNoDatabase
	}
	if userID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	inventories, err := r.daemons.ListDaemonLocalModels(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("listing daemon local models for user %s: %w", userID, err)
	}
	return inventories, nil
}

// SetDaemonStorageState stores the daemon's last-reported disk state, replacing
// the previous value.
func (r Reads) SetDaemonStorageState(ctx context.Context, daemonID string, stateJSON string) error {
	if r.daemons == nil {
		return ErrNoDatabase
	}
	if daemonID == "" {
		return fmt.Errorf("daemon ID cannot be empty")
	}
	if err := r.daemons.SetDaemonStorageState(ctx, daemonID, stateJSON); err != nil {
		return fmt.Errorf("updating daemon storage state: %w", err)
	}
	return nil
}

// GetDaemonStorageState returns the daemon's stored disk state; "" when it has
// none or there is no such daemon.
func (r Reads) GetDaemonStorageState(ctx context.Context, daemonID string) (string, error) {
	if r.daemons == nil {
		return "", ErrNoDatabase
	}
	if daemonID == "" {
		return "", fmt.Errorf("daemon ID cannot be empty")
	}
	state, err := r.daemons.GetDaemonStorageState(ctx, daemonID)
	if err != nil {
		return "", fmt.Errorf("reading daemon storage state: %w", err)
	}
	return state, nil
}

// ListDaemonStorageState returns the stored disk state of every daemon the user
// owns that has reported one, keyed by daemon ID.
func (r Reads) ListDaemonStorageState(ctx context.Context, userID string) (map[string]string, error) {
	if r.daemons == nil {
		return nil, ErrNoDatabase
	}
	if userID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	states, err := r.daemons.ListDaemonStorageState(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("listing daemon storage state for user %s: %w", userID, err)
	}
	return states, nil
}

// DaemonLastSeenAt reports the last time a gateway heard from the user's
// daemon: its attachment lease's last_stream_activity while a lease exists,
// else the last_seen_at its most recent released lease left behind. Zero when
// neither exists, or the daemon is not the user's.
//
// A lease outlives its stream when the gateway holding it dies without a
// teardown, so the lease is read whatever its age: a crashed gateway's lease
// is the only record that its daemon was there a moment ago.
func (r Reads) DaemonLastSeenAt(ctx context.Context, userID, daemonID string) (time.Time, error) {
	if r.daemons == nil {
		return time.Time{}, ErrNoDatabase
	}
	if userID == "" || daemonID == "" {
		return time.Time{}, fmt.Errorf("daemon last-seen lookup requires user ID and daemon ID")
	}
	seen, err := r.daemons.DaemonLastSeenAt(ctx, userID, daemonID)
	if err != nil {
		return time.Time{}, fmt.Errorf("reading daemon last seen: %w", err)
	}
	return seen, nil
}

// UpsertDaemonAttachment takes or renews the daemon's attachment lease. A
// lease of another user is only replaceable by the daemon row's owner (which
// heals a lease a past hijack left behind); otherwise it is
// db.ErrDaemonOwnedByAnotherUser and nothing is written.
func (r Reads) UpsertDaemonAttachment(ctx context.Context, att *core.DaemonAttachment) error {
	if r.attachments == nil {
		return ErrNoDatabase
	}
	if att == nil {
		return fmt.Errorf("daemon attachment cannot be nil")
	}
	if att.DaemonID == "" {
		return fmt.Errorf("daemon attachment requires daemon_id")
	}
	if att.UserID == "" {
		return fmt.Errorf("daemon attachment requires user_id")
	}
	if att.Source == "" {
		return fmt.Errorf("daemon attachment requires source")
	}
	now := time.Now().UTC()
	if att.AttachedAt.IsZero() {
		att.AttachedAt = now
	}
	if att.LastStreamActivity.IsZero() {
		att.LastStreamActivity = now
	}
	wrote, err := r.attachments.UpsertDaemonAttachment(ctx, att)
	if err != nil {
		return fmt.Errorf("upserting daemon attachment: %w", err)
	}
	if !wrote {
		return fmt.Errorf("%w: attachment for daemon %s", db.ErrDaemonOwnedByAnotherUser, att.DaemonID)
	}
	return nil
}

// DeleteStaleDaemonAttachments removes attachment rows whose reachability
// lease (last_stream_activity) has not been renewed for olderThan, and
// returns how many were deleted.
//
// This is the GC for a leak that is structural, not incidental:
// ReleaseDaemonAttachment runs only on graceful teardown, so a gateway that
// crashes, is rescheduled, or is redeployed strands every row it owned with
// nothing left in the world that knows to clean it up. Dev's registry on
// 2026-08-24 still carried 0c9cff04 (29 days stale) and 81dc53c1 (a workspace
// pod deleted 51 days earlier); both had permanently pinned /flow-health at
// 503. Nothing in the in-memory sweeper can fix this — it reaps connections
// this PROCESS holds, and the orphans' processes are long gone.
//
// Safe across replicas without any coordination: a live stream renews its
// lease on every inbound heartbeat (15s), so a row untouched for olderThan
// cannot belong to a live stream on ANY gateway. The DELETE re-evaluates
// last_stream_activity at execution time, so a concurrent reconnect (whose
// upsert sets the lease to now) is never raced away.
func (r Reads) DeleteStaleDaemonAttachments(ctx context.Context, olderThan time.Duration) (int64, error) {
	if r.attachments == nil {
		return 0, ErrNoDatabase
	}
	if olderThan <= 0 {
		return 0, fmt.Errorf("stale threshold must be positive")
	}
	n, err := r.attachments.DeleteStaleDaemonAttachments(ctx, time.Now().UTC().Add(-olderThan))
	if err != nil {
		return 0, fmt.Errorf("deleting stale daemon attachments: %w", err)
	}
	return n, nil
}

// IsDaemonAttached reports whether any of the user's daemons has a lease
// renewed within staleThreshold.
func (r Reads) IsDaemonAttached(ctx context.Context, userID string, staleThreshold time.Duration) (bool, error) {
	if r.attachments == nil {
		return false, ErrNoDatabase
	}
	if userID == "" {
		return false, fmt.Errorf("user ID cannot be empty")
	}
	return r.attachments.IsUserDaemonAttached(ctx, userID, time.Now().UTC().Add(-staleThreshold))
}

// ClaimOfflineDaemon atomically reserves an offline machine for registration.
func (r Reads) ClaimOfflineDaemon(ctx context.Context, daemonID, userID, credentialOrg string, now time.Time, staleThreshold time.Duration) (bool, error) {
	if r.attachments == nil {
		return false, ErrNoDatabase
	}
	return r.attachments.ClaimOfflineDaemon(ctx, daemonID, userID, credentialOrg, now, now.Add(-staleThreshold))
}

// IsDaemonIDAttached reports whether the daemon has a fresh attachment lease.
func (r Reads) IsDaemonIDAttached(ctx context.Context, daemonID string, staleThreshold time.Duration) (bool, error) {
	if r.attachments == nil {
		return false, ErrNoDatabase
	}
	if daemonID == "" {
		return false, fmt.Errorf("daemon ID cannot be empty")
	}
	return r.attachments.IsDaemonIDAttached(ctx, daemonID, time.Now().UTC().Add(-staleThreshold))
}

// ListAllDaemonAttachments returns every attachment row regardless of source.
// Used by the gateway's /flow-health endpoint, which cross-checks the rows
// against the streams it actually holds — the rows alone cannot say whether a
// daemon is still expected to be there.
func (r Reads) ListAllDaemonAttachments(ctx context.Context) ([]*core.DaemonAttachment, error) {
	if r.attachments == nil {
		return nil, ErrNoDatabase
	}
	return r.attachments.ListAllDaemonAttachments(ctx)
}

// ListFreshDaemonAttachmentsForUser returns the user's attachment rows whose
// last_stream_activity is within the stale threshold — the full liveness
// records (including memory telemetry) behind ListAttachedDaemonIDsForUser's
// id-only view.
func (r Reads) ListFreshDaemonAttachmentsForUser(ctx context.Context, userID string, staleThreshold time.Duration) ([]*core.DaemonAttachment, error) {
	if r.attachments == nil {
		return nil, ErrNoDatabase
	}
	if userID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	return r.attachments.ListFreshDaemonAttachmentsForUser(ctx, userID, time.Now().UTC().Add(-staleThreshold))
}

// ListAttachedDaemonIDsForUser returns the ids of the user's daemons whose
// lease was renewed within staleThreshold.
func (r Reads) ListAttachedDaemonIDsForUser(ctx context.Context, userID string, staleThreshold time.Duration) ([]string, error) {
	if r.attachments == nil {
		return nil, ErrNoDatabase
	}
	if userID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	return r.attachments.ListAttachedDaemonIDsForUser(ctx, userID, time.Now().UTC().Add(-staleThreshold))
}

// SetDefaultDaemon makes daemonID the user's default machine, replacing any
// previous one; "" clears it. A machine the user does not own (or that does
// not exist) is svcerr.NotFound, and nothing changes. It runs in a
// transaction of its own, or joins the one on ctx.
func (r Repo) SetDefaultDaemon(ctx context.Context, userID, daemonID string) error {
	if r.Context == nil {
		return ErrNoDatabase
	}
	if userID == "" {
		return fmt.Errorf("user ID cannot be empty")
	}
	// ReadCommitted: SetDefaultDaemon locks the user's rows first, and that
	// lock is what makes the clear-then-set correct.
	return r.RunTx(ctx, orm.ReadCommitted.WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		owned, err := r.daemons.SetDefaultDaemon(txCtx, userID, daemonID)
		if err != nil {
			return fmt.Errorf("failed to set default daemon for user %s: %w", userID, err)
		}
		if !owned {
			return svcerr.NotFound("daemon")
		}
		return nil
	})
}

// ChatHasEndUser reports whether the chat was started for an Engine end user
// (toolexec.EndUserChats).
func (r Reads) ChatHasEndUser(ctx context.Context, chatID string) (bool, error) {
	if r.db == nil {
		return false, ErrNoDatabase
	}
	return store.ChatHasEndUser(ctx, r.db, chatID)
}
