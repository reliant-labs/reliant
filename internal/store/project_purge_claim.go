// Copyright (c) 2025 Reliant Labs
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// ProjectPurgeHold keeps a purge's claim on its project while the purge runs.
// A claim is taken from a purge that has not renewed it for the lease, and a
// large project takes hours, so without renewal a second worker purged the
// same project beside the first and both reported it.
//
// It is one purge's, and not safe for concurrent use.
type ProjectPurgeHold struct {
	claim core.ProjectPurgeClaim
	every time.Duration
	now   func() time.Time
}

// HoldProjectPurge holds claim, renewing it once it is every old by now.
func HoldProjectPurge(claim core.ProjectPurgeClaim, every time.Duration, now func() time.Time) *ProjectPurgeHold {
	return &ProjectPurgeHold{claim: claim, every: every, now: now}
}

// restamp moves the claim to at, only while it is still this purge's: its
// stamp unchanged, the project still scheduled and still its owner's.
// Otherwise it is core.ErrProjectPurgeClaimLost.
func (h *ProjectPurgeHold) restamp(ctx context.Context, db orm.Context, at time.Time) error {
	at = purgeClaimTime(at)
	if err := projectDeleteBatch(ctx, db, func(ctx context.Context) error {
		res, err := db.Bun().NewRaw(`UPDATE projects SET purge_started_at = ?3
WHERE id = ?0 AND user_id = ?1 AND delete_after IS NOT NULL AND purge_started_at = ?2`,
			h.claim.ProjectID, h.claim.OwnerUserID, h.claim.At, at).Exec(ctx)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return core.ErrProjectPurgeClaimLost
		}
		return nil
	}); err != nil {
		return err
	}
	h.claim.At = at
	return nil
}

// renew renews a claim that is due for it.
func (h *ProjectPurgeHold) renew(ctx context.Context, db orm.Context) error {
	now := h.now()
	if now.Sub(h.claim.At) < h.every {
		return nil
	}
	if err := h.restamp(ctx, db, now); err != nil {
		return fmt.Errorf("renew the purge's claim: %w", err)
	}
	return nil
}

// Release gives up the claim of a purge that stopped part way, so the purge
// worker takes the project at its next pass instead of once lease has passed.
// The claim is aged rather than cleared: purge_started_at is also what refuses
// a restore.
func (h *ProjectPurgeHold) Release(ctx context.Context, db orm.Context, lease time.Duration) error {
	if err := h.restamp(ctx, db, h.now().Add(-lease)); err != nil {
		return fmt.Errorf("release the purge's claim: %w", err)
	}
	return nil
}

// lockHeld locks the project's row for its delete, only while the claim is
// still this purge's.
func (h *ProjectPurgeHold) lockHeld(ctx context.Context, db orm.Context) error {
	var ids []string
	if err := db.Bun().NewRaw(`SELECT id FROM projects
WHERE id = ?0 AND user_id = ?1 AND delete_after IS NOT NULL AND purge_started_at = ?2 FOR UPDATE`,
		h.claim.ProjectID, h.claim.OwnerUserID, h.claim.At).Scan(ctx, &ids); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("lock the project: %w", err)
	}
	if len(ids) == 0 {
		return core.ErrProjectPurgeClaimLost
	}
	return nil
}

// heldDB renews the claim, when due, before each transaction: every slice and
// batch of a project's delete is one.
type heldDB struct {
	orm.Context
	hold *ProjectPurgeHold
}

func (d heldDB) RunTx(ctx context.Context, policy orm.TxPolicy, f func(ctx context.Context) error) error {
	if err := d.hold.renew(ctx, d.Context); err != nil {
		return err
	}
	return d.Context.RunTx(ctx, policy, f)
}

// DeleteClaimedProject is DeleteUserProject for a purge that claimed the
// project: it renews the claim as it goes, and stops with
// core.ErrProjectPurgeClaimLost once the claim is not hold's any more.
func DeleteClaimedProject(ctx context.Context, db orm.Context, hold *ProjectPurgeHold) error {
	return deleteUserProject(ctx, heldDB{db, hold}, hold.claim.ProjectID, hold.claim.OwnerUserID, hold, defaultProjectDeleteSizes)
}
