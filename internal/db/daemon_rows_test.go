// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
)

// The daemon rows these tests seed and read go straight through the store
// queries: the guarded registry methods over them (the empty-id refusals, the
// ownership sentinels) are rowreads' (internal/rowreads/daemons.go), which
// this package cannot import. Each helper takes the repository as its second
// argument and otherwise reads like the method it stands in for.

func upsertDaemon(ctx context.Context, r *TestDB, d *Daemon) error {
	now := time.Now().UTC()
	createdAt := d.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	}
	wrote, err := store.UpsertDaemonRegistration(ctx, r.ORM(), d, createdAt, now)
	if err == nil && !wrote {
		err = ErrDaemonOwnedByAnotherUser
	}
	return err
}

func upsertDaemonAttachment(ctx context.Context, r *TestDB, att *DaemonAttachment) error {
	now := time.Now().UTC()
	if att.AttachedAt.IsZero() {
		att.AttachedAt = now
	}
	if att.LastStreamActivity.IsZero() {
		att.LastStreamActivity = now
	}
	wrote, err := store.UpsertDaemonAttachment(ctx, r.ORM(), att)
	if err == nil && !wrote {
		err = ErrDaemonOwnedByAnotherUser
	}
	return err
}

func applyDaemonLifecycle(ctx context.Context, r *TestDB, lc DaemonLifecycleUpdate) (bool, error) {
	return store.ApplyDaemonLifecycle(ctx, r.ORM(), lc)
}

func listDaemonsByUserID(ctx context.Context, r *TestDB, userID string) ([]*Daemon, error) {
	return store.ListDaemonsByUserID(ctx, r.ORM(), userID)
}

func daemonLastSeenAt(ctx context.Context, r *TestDB, userID, daemonID string) (time.Time, error) {
	return store.DaemonLastSeenAt(ctx, r.ORM(), userID, daemonID)
}

func deleteStaleDaemonAttachments(ctx context.Context, r *TestDB, olderThan time.Duration) (int64, error) {
	return store.DeleteStaleDaemonAttachments(ctx, r.ORM(), time.Now().UTC().Add(-olderThan))
}

func isDaemonIDAttached(ctx context.Context, r *TestDB, daemonID string, staleThreshold time.Duration) (bool, error) {
	return store.IsDaemonIDAttached(ctx, r.ORM(), daemonID, time.Now().UTC().Add(-staleThreshold))
}

func listAllDaemonAttachments(ctx context.Context, r *TestDB) ([]*DaemonAttachment, error) {
	return store.ListAllDaemonAttachments(ctx, r.ORM())
}

func listFreshDaemonAttachmentsForUser(ctx context.Context, r *TestDB, userID string, staleThreshold time.Duration) ([]*DaemonAttachment, error) {
	return store.ListFreshDaemonAttachmentsForUser(ctx, r.ORM(), userID, time.Now().UTC().Add(-staleThreshold))
}
