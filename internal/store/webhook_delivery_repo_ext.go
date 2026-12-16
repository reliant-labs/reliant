// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for WebhookDelivery: the webhook delivery log
// (internal/webhookout). Every function takes and returns internal/db/core
// types.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
<<<<<<< HEAD
=======
	"github.com/reliant-labs/forge/pkg/svcerr"
>>>>>>> refs/remotes/origin/main

	"github.com/reliant-labs/reliant/internal/db/core"
)

const webhookDeliveryColumns = `id, endpoint_id, org_id, run_id, seq, event_type, status, attempts,
<<<<<<< HEAD
	last_status_code, last_error, last_latency_ms, last_attempt_at, created_at, completed_at`
=======
	last_status_code, last_error, last_latency_ms, last_attempt_at, created_at, completed_at, dispatch_generation, dispatch_pending`
>>>>>>> refs/remotes/origin/main

func scanWebhookDelivery(row interface{ Scan(...any) error }) (*core.WebhookDelivery, error) {
	var (
		d            core.WebhookDelivery
		typ, status  string
		code, millis sql.NullInt32
		lastErr      sql.NullString
	)
	if err := row.Scan(&d.ID, &d.EndpointID, &d.OrgID, &d.RunID, &d.Seq, &typ, &status, &d.Attempts,
<<<<<<< HEAD
		&code, &lastErr, &millis, &d.LastAttemptAt, &d.CreatedAt, &d.CompletedAt); err != nil {
=======
		&code, &lastErr, &millis, &d.LastAttemptAt, &d.CreatedAt, &d.CompletedAt, &d.DispatchGeneration, &d.DispatchPending); err != nil {
>>>>>>> refs/remotes/origin/main
		return nil, err
	}
	d.EventType, d.Status, d.LastError = core.RunLogEventType(typ), core.WebhookDeliveryStatus(status), lastErr.String
	if code.Valid {
		v := int(code.Int32)
		d.LastStatusCode = &v
	}
	if millis.Valid {
		v := int(millis.Int32)
		d.LastLatencyMs = &v
	}
	return &d, nil
}

// EnsureWebhookDelivery records delivery d as pending unless its id is already
// recorded, and reports whether this call created it. A fan-out that runs
// twice for one event therefore leaves one row.
func EnsureWebhookDelivery(ctx context.Context, db orm.Context, d *core.WebhookDelivery) (bool, error) {
	res, err := db.Exec(ctx, `
INSERT INTO webhook_deliveries (id, endpoint_id, org_id, run_id, seq, event_type, status, created_at)
VALUES ($1, $2, $3, $4, $5, $6, 'pending', $7)
ON CONFLICT DO NOTHING`, d.ID, d.EndpointID, d.OrgID, d.RunID, d.Seq, string(d.EventType), d.CreatedAt)
	if err != nil {
		return false, fmt.Errorf("record webhook delivery: %w", err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// LoadWebhookDelivery reads one delivery; a missing one is
// core.ErrWebhookDeliveryNotFound.
func LoadWebhookDelivery(ctx context.Context, db orm.Context, id string) (*core.WebhookDelivery, error) {
	d, err := scanWebhookDelivery(db.QueryRow(ctx, `SELECT `+webhookDeliveryColumns+` FROM webhook_deliveries WHERE id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, core.ErrWebhookDeliveryNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("load webhook delivery: %w", err)
	}
	return d, nil
}

// ListWebhookDeliveriesForEndpoint lists an endpoint's deliveries newest
// first, at most limit, starting after the cursor (beforeCreated, beforeID)
// when beforeID is non-empty. A non-empty status keeps only that status.
func ListWebhookDeliveriesForEndpoint(ctx context.Context, db orm.Context, endpointID string, status core.WebhookDeliveryStatus, beforeCreated time.Time, beforeID string, limit int) ([]*core.WebhookDelivery, error) {
	if limit <= 0 {
		return nil, nil
	}
	rows, err := db.Query(ctx, `SELECT `+webhookDeliveryColumns+` FROM webhook_deliveries
WHERE endpoint_id = $1 AND ($2 = '' OR status = $2)
  AND ($4 = '' OR (created_at, id) < ($3::timestamptz, $4))
ORDER BY created_at DESC, id DESC LIMIT $5`, endpointID, string(status), beforeCreated, beforeID, limit)
	if err != nil {
		return nil, fmt.Errorf("list webhook deliveries: %w", err)
	}
	defer rows.Close()
	var out []*core.WebhookDelivery
	for rows.Next() {
		d, err := scanWebhookDelivery(rows)
		if err != nil {
			return nil, fmt.Errorf("scan webhook delivery: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// RecordWebhookDeliveryAttempt appends attempt a to its delivery and updates
// the delivery's summary in one statement: the attempt number is the
// delivery's next, and a successful attempt settles the delivery as
// succeeded. It returns the attempt number; a missing delivery is
// core.ErrWebhookDeliveryNotFound.
func RecordWebhookDeliveryAttempt(ctx context.Context, db orm.Context, a core.WebhookDeliveryAttempt) (int, error) {
	var n int
	err := db.QueryRow(ctx, `
WITH d AS (
    UPDATE webhook_deliveries
       SET attempts = attempts + 1, last_status_code = $2, last_error = $3, last_latency_ms = $4,
           last_attempt_at = $5,
           status = CASE WHEN $6 THEN 'succeeded' ELSE status END,
           completed_at = CASE WHEN $6 THEN $5 ELSE completed_at END
<<<<<<< HEAD
     WHERE id = $1
=======
     WHERE id = $1 AND dispatch_generation = $7 AND status = 'pending'
>>>>>>> refs/remotes/origin/main
    RETURNING attempts
)
INSERT INTO webhook_delivery_attempts (delivery_id, attempt, attempted_at, status_code, latency_ms, error, succeeded)
SELECT $1, d.attempts, $5, $2, $4, $3, $6 FROM d
RETURNING attempt`,
<<<<<<< HEAD
		a.DeliveryID, a.StatusCode, nullString(a.Error), a.LatencyMs, a.AttemptedAt, a.Succeeded).Scan(&n)
=======
		a.DeliveryID, a.StatusCode, nullString(a.Error), a.LatencyMs, a.AttemptedAt, a.Succeeded, a.DispatchGeneration).Scan(&n)
>>>>>>> refs/remotes/origin/main
	if errors.Is(err, sql.ErrNoRows) {
		return 0, core.ErrWebhookDeliveryNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("record webhook delivery attempt: %w", err)
	}
	return n, nil
}

// FailWebhookDelivery settles a pending delivery as failed with reason. A
// delivery that already settled is left as it is.
func FailWebhookDelivery(ctx context.Context, db orm.Context, id, reason string, at time.Time) error {
	_, err := db.Exec(ctx, `
UPDATE webhook_deliveries SET status = 'failed', last_error = COALESCE($2, last_error), completed_at = $3
 WHERE id = $1 AND status = 'pending'`, id, nullString(reason), at)
	if err != nil {
		return fmt.Errorf("fail webhook delivery: %w", err)
	}
	return nil
}

// ReopenWebhookDelivery puts a settled delivery back to pending, for a manual
// redelivery. Its attempts are kept: the next is numbered after them.
func ReopenWebhookDelivery(ctx context.Context, db orm.Context, id string) error {
<<<<<<< HEAD
	_, err := db.Exec(ctx, `UPDATE webhook_deliveries SET status = 'pending', completed_at = NULL WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("reopen webhook delivery: %w", err)
	}
	return nil
=======
	res, err := db.Exec(ctx, `UPDATE webhook_deliveries
SET status = 'pending', completed_at = NULL, dispatch_generation = dispatch_generation + 1, dispatch_pending = true
WHERE id = $1 AND status <> 'pending' AND NOT dispatch_pending`, id)
	if err != nil {
		return fmt.Errorf("reopen webhook delivery: %w", err)
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return svcerr.FailedPrecondition("the delivery is still in flight")
	}
	return err
>>>>>>> refs/remotes/origin/main
}

// UnreopenWebhookDelivery undoes ReopenWebhookDelivery when the redelivery's
// workflow never started: the delivery goes back to the status and
// completion time it had, so it is not left pending with nothing to settle
// it. A delivery no longer pending is left as it is.
func UnreopenWebhookDelivery(ctx context.Context, db orm.Context, id string, status core.WebhookDeliveryStatus, completedAt *time.Time) error {
	_, err := db.Exec(ctx, `UPDATE webhook_deliveries SET status = $2, completed_at = $3 WHERE id = $1 AND status = 'pending'`, id, string(status), completedAt)
	if err != nil {
		return fmt.Errorf("unreopen webhook delivery: %w", err)
	}
	return nil
}

<<<<<<< HEAD
=======
// ListWebhookDispatches returns durable redelivery intents not yet acknowledged.
func ListWebhookDispatches(ctx context.Context, db orm.Context, limit int) ([]*core.WebhookDelivery, error) {
	rows, err := db.Query(ctx, `SELECT `+webhookDeliveryColumns+` FROM webhook_deliveries WHERE dispatch_pending ORDER BY id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*core.WebhookDelivery
	for rows.Next() {
		d, err := scanWebhookDelivery(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// AckWebhookDispatch clears only the intent whose workflow was accepted.
func AckWebhookDispatch(ctx context.Context, db orm.Context, id string, generation int64) error {
	_, err := db.Exec(ctx, `UPDATE webhook_deliveries SET dispatch_pending = false WHERE id = $1 AND dispatch_generation = $2`, id, generation)
	return err
}

// FailWebhookDeliveryGeneration settles only this generation, never a later redelivery.
func FailWebhookDeliveryGeneration(ctx context.Context, db orm.Context, id string, generation int64, reason string, at time.Time) error {
	_, err := db.Exec(ctx, `UPDATE webhook_deliveries SET status = 'failed', last_error = COALESCE($3, last_error), completed_at = $4 WHERE id = $1 AND dispatch_generation = $2 AND status = 'pending'`, id, generation, nullString(reason), at)
	return err
}

>>>>>>> refs/remotes/origin/main
// WebhookDeliveryExtra carries fields on WebhookDelivery that are NOT columns.
// Every field MUST carry the `bun:"-"` tag.
type WebhookDeliveryExtra struct {
}
