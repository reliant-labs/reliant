// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for LedgerRetentionTurn: which worker may run
// ledger retention, and whether a person stopped it (internal/app
// LedgerRetention, `reliant db retention`).
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
)

// LedgerRetentionTurnName is the one ledger_retention_turns row.
const LedgerRetentionTurnName = "ledger_retention"

var (
	// ErrLedgerRetentionStopped: a person stopped ledger retention.
	ErrLedgerRetentionStopped = errors.New("ledger retention is stopped")
	// ErrLedgerRetentionTurnTaken: another worker has the turn.
	ErrLedgerRetentionTurnTaken = errors.New("another worker has the ledger retention turn")
)

// takeLedgerRetentionTurnSQL gives holder $2 the turn for $3 seconds from
// now, unless it is stopped or another holder's has not run out. The holder's
// own renewal is the same statement.
const takeLedgerRetentionTurnSQL = `
INSERT INTO ledger_retention_turns AS t (name, holder, held_until, updated_at)
VALUES ($1, $2, now() + make_interval(secs => $3), now())
ON CONFLICT (name) DO UPDATE
SET holder = EXCLUDED.holder, held_until = EXCLUDED.held_until, updated_at = now()
WHERE t.stopped_at IS NULL AND (t.holder = EXCLUDED.holder OR t.held_until <= now())`

// TakeLedgerRetentionTurn takes or renews the turn for holder until lease from
// now. It returns ErrLedgerRetentionStopped or ErrLedgerRetentionTurnTaken
// when holder may not have it.
func TakeLedgerRetentionTurn(ctx context.Context, db orm.Context, holder string, lease time.Duration) error {
	res, err := db.Exec(ctx, takeLedgerRetentionTurnSQL, LedgerRetentionTurnName, holder, lease.Seconds())
	if err != nil {
		return fmt.Errorf("take ledger retention turn: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("take ledger retention turn: %w", err)
	}
	if n > 0 {
		return nil
	}
	turn, err := ReadLedgerRetentionTurn(ctx, db)
	if err != nil {
		return err
	}
	if turn.StoppedAt != nil {
		return ErrLedgerRetentionStopped
	}
	return ErrLedgerRetentionTurnTaken
}

// EndLedgerRetentionTurn gives holder's turn up, so another worker need not
// wait the lease out. A turn holder no longer has is left alone.
func EndLedgerRetentionTurn(ctx context.Context, db orm.Context, holder string) error {
	if _, err := db.Exec(ctx, `UPDATE ledger_retention_turns SET held_until = now(), updated_at = now() WHERE name = $1 AND holder = $2 AND held_until > now()`, LedgerRetentionTurnName, holder); err != nil {
		return fmt.Errorf("end ledger retention turn: %w", err)
	}
	return nil
}

// ReadLedgerRetentionTurn returns the turn's row, or an empty one when no
// worker has ever taken it and nobody stopped it.
func ReadLedgerRetentionTurn(ctx context.Context, db orm.Context) (*LedgerRetentionTurn, error) {
	var rows []*LedgerRetentionTurn
	if err := db.Bun().NewSelect().Model(&rows).Where("name = ?", LedgerRetentionTurnName).Scan(ctx); err != nil {
		return nil, fmt.Errorf("read ledger retention turn: %w", err)
	}
	if len(rows) == 0 {
		return &LedgerRetentionTurn{Name: LedgerRetentionTurnName}, nil
	}
	return rows[0], nil
}

// StopLedgerRetention stops ledger retention on every worker, before its next
// batch, until StartLedgerRetention. Stopping it again keeps the first time.
func StopLedgerRetention(ctx context.Context, db orm.Context, reason string) error {
	if _, err := db.Exec(ctx, `
INSERT INTO ledger_retention_turns AS t (name, stopped_at, stopped_reason) VALUES ($1, now(), $2)
ON CONFLICT (name) DO UPDATE
SET stopped_at = COALESCE(t.stopped_at, now()), stopped_reason = EXCLUDED.stopped_reason, updated_at = now()`, LedgerRetentionTurnName, reason); err != nil {
		return fmt.Errorf("stop ledger retention: %w", err)
	}
	return nil
}

// StartLedgerRetention undoes StopLedgerRetention. It turns nothing on: the
// retention periods do.
func StartLedgerRetention(ctx context.Context, db orm.Context) error {
	if _, err := db.Exec(ctx, `UPDATE ledger_retention_turns SET stopped_at = NULL, stopped_reason = '', updated_at = now() WHERE name = $1`, LedgerRetentionTurnName); err != nil {
		return fmt.Errorf("start ledger retention: %w", err)
	}
	return nil
}

// LedgerRetentionTurnExtra carries fields on LedgerRetentionTurn that are NOT columns — computed
// values, transient state, anything derived rather than stored. LedgerRetentionTurn is
// embedded on LedgerRetentionTurnExtra (see ledger_retention_turn_orm.go), so a field added here is a field on
// every LedgerRetentionTurn value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type LedgerRetentionTurnExtra struct {
}
