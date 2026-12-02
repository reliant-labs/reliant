package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
)

// The run_start_idempotency_keys table: one row per (caller, idempotency_key)
// a RunService.StartRun named. internal/runstart owns the rules (the lease,
// the 24-hour window, the request hash, the derived client message id); these
// are its statements, and ClaimRunStartKey is the state machine, because it
// must decide and write under one row lock.

// RunStartKeyOutcome is what claiming a key decided.
type RunStartKeyOutcome string

const (
	// RunStartKeyProceed: this call holds the key's lease and starts the run,
	// under RunStartKeyClaim.Generation.
	RunStartKeyProceed RunStartKeyOutcome = "proceed"
	// RunStartKeyReplay: the key is bound to RunStartKeyClaim.RunID by a call
	// with the same request; answer with that run.
	RunStartKeyReplay RunStartKeyOutcome = "replay"
	// RunStartKeyConflict: the key is held by a different request, bound to
	// RunStartKeyClaim.RunID (empty while that request is still starting).
	RunStartKeyConflict RunStartKeyOutcome = "conflict"
	// RunStartKeyInFlight: a call with the same request holds the lease and
	// has not recorded a run yet.
	RunStartKeyInFlight RunStartKeyOutcome = "in_flight"
)

// RunStartKeyClaim is the outcome of ClaimRunStartKey.
type RunStartKeyClaim struct {
	Outcome RunStartKeyOutcome
	// Generation is the key's binding the caller proceeds under (Proceed only).
	Generation string
<<<<<<< HEAD
=======
	// Recovering means an earlier lease expired without a definitive result.
	Recovering bool
>>>>>>> origin/main
	// RunID is the run the key is bound to (Replay, and Conflict when bound).
	RunID string
}

// RunStartKeyClaimArgs is one claim of a key.
type RunStartKeyClaimArgs struct {
	UserID      string
	Key         string
	RequestHash string
	// NewGeneration is the generation the key takes if this claim (re)binds
	// it. A claim that re-takes an unbound key for the same request keeps the
	// stored generation instead.
	NewGeneration string
	// Now is the caller's clock; Lease and TTL are measured from it.
	Now   time.Time
	Lease time.Duration
	TTL   time.Duration
}

// runStartKeyClaimAttempts bounds the insert-or-lock loop. A second pass is
// needed only when the row the insert collided with was pruned before the
// lock reached it; a third never is.
const runStartKeyClaimAttempts = 3

// ClaimRunStartKey claims (user, key) for a start of the request whose hash is
// a.RequestHash, in one READ COMMITTED transaction (it opens one, or joins the
// one ctx carries):
//
//  1. No row: insert one (new generation, leased) and proceed.
//  2. Expired (created_at <= now-TTL), not leased and not awaiting recovery:
//     rebind it (new generation and hash, no run, leased, created now).
//  3. Bound to a run: the same hash replays it, a different one conflicts.
//  4. Leased (a start in flight): the same hash is in flight, a different one
//     conflicts with no run.
//  5. Neither bound nor leased (an earlier start failed and released it, or
//     crashed and its lease ran out): the same hash re-takes the lease under
//     the SAME generation, so a retry derives the same client message id; a
//     different hash conflicts if the lease expired (uncertain start), and
//     rebinds only if Release explicitly cleared the lease.
//
// Concurrent claims of one key serialize on its row: the insert waits for an
// uncommitted insert of the same key, and the lock for any other claim.
func ClaimRunStartKey(ctx context.Context, db orm.Context, a RunStartKeyClaimArgs) (RunStartKeyClaim, error) {
	if a.UserID == "" || a.Key == "" || a.RequestHash == "" || a.NewGeneration == "" {
		return RunStartKeyClaim{}, errors.New("claim run start key: user, key, request hash and generation are required")
	}
	now := a.Now.UTC()
	leaseUntil := now.Add(a.Lease)
	var claim RunStartKeyClaim
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		for range runStartKeyClaimAttempts {
			var inserted string
			err := db.QueryRow(ctx, `INSERT INTO run_start_idempotency_keys
    (user_id, idempotency_key, request_hash, generation, claimed_until, created_at)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT DO NOTHING
RETURNING generation`, a.UserID, a.Key, a.RequestHash, a.NewGeneration, leaseUntil, now).Scan(&inserted)
			if err == nil {
				claim = RunStartKeyClaim{Outcome: RunStartKeyProceed, Generation: inserted}
				return nil
			}
			if !isNoRows(err) {
				return fmt.Errorf("insert run start key: %w", err)
			}

			var (
				hash, generation string
				runID            sql.NullString
				claimedUntil     sql.NullTime
				createdAt        time.Time
			)
			err = db.QueryRow(ctx, `SELECT request_hash, generation, run_id, claimed_until, created_at
FROM run_start_idempotency_keys
WHERE user_id = $1 AND idempotency_key = $2
FOR UPDATE`, a.UserID, a.Key).Scan(&hash, &generation, &runID, &claimedUntil, &createdAt)
			if isNoRows(err) {
				continue // pruned between the insert and the lock: insert again
			}
			if err != nil {
				return fmt.Errorf("lock run start key: %w", err)
			}

			leased := claimedUntil.Valid && claimedUntil.Time.After(now)
			expired := !createdAt.After(now.Add(-a.TTL))
			sameRequest := hash == a.RequestHash
			switch {
			case expired && !leased && (runID.Valid || !claimedUntil.Valid):
				claim, err = rebindRunStartKey(ctx, db, a, leaseUntil, now)
				return err
			case runID.Valid:
				if sameRequest {
					claim = RunStartKeyClaim{Outcome: RunStartKeyReplay, RunID: runID.String}
				} else {
					claim = RunStartKeyClaim{Outcome: RunStartKeyConflict, RunID: runID.String}
				}
				return nil
			case leased:
				if sameRequest {
					claim = RunStartKeyClaim{Outcome: RunStartKeyInFlight}
				} else {
					claim = RunStartKeyClaim{Outcome: RunStartKeyConflict}
				}
				return nil
			case sameRequest:
				if _, err := db.Exec(ctx, `UPDATE run_start_idempotency_keys SET claimed_until = $3
WHERE user_id = $1 AND idempotency_key = $2`, a.UserID, a.Key, leaseUntil); err != nil {
					return fmt.Errorf("re-claim run start key: %w", err)
				}
<<<<<<< HEAD
				claim = RunStartKeyClaim{Outcome: RunStartKeyProceed, Generation: generation}
=======
				claim = RunStartKeyClaim{Outcome: RunStartKeyProceed, Generation: generation, Recovering: claimedUntil.Valid}
>>>>>>> origin/main
				return nil
			default:
				if claimedUntil.Valid {
					// An expired lease is not evidence of failure: the owner
					// may have committed and crashed before Complete. Only
					// its original request can recover that generation.
					claim = RunStartKeyClaim{Outcome: RunStartKeyConflict}
					return nil
				}
				claim, err = rebindRunStartKey(ctx, db, a, leaseUntil, now)
				return err
			}
		}
		return errors.New("claim run start key: the key's row kept disappearing")
	})
	if err != nil {
		return RunStartKeyClaim{}, err
	}
	return claim, nil
}

// rebindRunStartKey binds a locked key afresh to a.RequestHash under
// a.NewGeneration, leased and created now.
func rebindRunStartKey(ctx context.Context, db orm.Context, a RunStartKeyClaimArgs, leaseUntil, now time.Time) (RunStartKeyClaim, error) {
	if _, err := db.Exec(ctx, `UPDATE run_start_idempotency_keys
SET request_hash = $3, generation = $4, run_id = NULL, claimed_until = $5, created_at = $6
WHERE user_id = $1 AND idempotency_key = $2`, a.UserID, a.Key, a.RequestHash, a.NewGeneration, leaseUntil, now); err != nil {
		return RunStartKeyClaim{}, fmt.Errorf("rebind run start key: %w", err)
	}
	return RunStartKeyClaim{Outcome: RunStartKeyProceed, Generation: a.NewGeneration}, nil
}

// CompleteRunStartKey binds (user, key) to runID and ends its lease, if the
// key is still unbound under generation. bound is false when it is not: the
// key was rebound by another request after this start's lease ran out, or a
// concurrent retry of the same start bound it first.
func CompleteRunStartKey(ctx context.Context, db orm.Context, userID, key, generation, runID string) (bound bool, err error) {
	if runID == "" {
		return false, errors.New("complete run start key: run id is required")
	}
	res, err := db.Exec(ctx, `UPDATE run_start_idempotency_keys SET run_id = $4, claimed_until = NULL
WHERE user_id = $1 AND idempotency_key = $2 AND generation = $3 AND run_id IS NULL`, userID, key, generation, runID)
	if err != nil {
		return false, fmt.Errorf("complete run start key: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("complete run start key: %w", err)
	}
	return n > 0, nil
}

// ReleaseRunStartKey ends the lease of a start that failed before it recorded
// a run, so a retry proceeds at once instead of waiting the lease out. A key
// already bound, or rebound under another generation, is left alone.
func ReleaseRunStartKey(ctx context.Context, db orm.Context, userID, key, generation string) error {
	if _, err := db.Exec(ctx, `UPDATE run_start_idempotency_keys SET claimed_until = NULL
WHERE user_id = $1 AND idempotency_key = $2 AND generation = $3 AND run_id IS NULL`, userID, key, generation); err != nil {
		return fmt.Errorf("release run start key: %w", err)
	}
	return nil
}

// PruneRunStartKeys deletes up to limit keys whose window ended at or before
// cutoff (created_at <= cutoff) and that no start holds a lease on at now,
// oldest first, and returns how many it deleted. Unbound expired leases are
// retained until recovery resolves the uncertain start. A claim holding a row's
// lock is skipped, not waited for.
func PruneRunStartKeys(ctx context.Context, db orm.Context, cutoff, now time.Time, limit int) (int64, error) {
	if limit <= 0 {
		return 0, nil
	}
	res, err := db.Exec(ctx, `DELETE FROM run_start_idempotency_keys
WHERE (user_id, idempotency_key) IN (
    SELECT user_id, idempotency_key FROM run_start_idempotency_keys
    WHERE created_at <= $1 AND (claimed_until IS NULL OR (run_id IS NOT NULL AND claimed_until <= $2))
    ORDER BY created_at
    LIMIT $3
    FOR UPDATE SKIP LOCKED)`, cutoff.UTC(), now.UTC(), limit)
	if err != nil {
		return 0, fmt.Errorf("prune run start keys: %w", err)
	}
	return res.RowsAffected()
}

// isNoRows reports a QueryRow that found no row.
func isNoRows(err error) bool {
	return errors.Is(err, sql.ErrNoRows) || errors.Is(err, orm.ErrNoRows)
}
