// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for WebhookOutbox: the run events awaiting
// webhook fan-out. ProjectRunEvent writes a row in the same statement as the
// run_event_log row (projectRunEventSQL's hook); the relay
// (internal/webhookout/delivery) claims, fans out and deletes it.
package store

import (
	"context"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// ClaimWebhookOutbox leases up to max unleased (or lease-expired) rows until
// leaseUntil, oldest first, and returns them. Rows another relay holds are
// skipped (SKIP LOCKED), so several relays share the queue.
func ClaimWebhookOutbox(ctx context.Context, db orm.Context, now, leaseUntil time.Time, max int) ([]core.WebhookOutboxRow, error) {
	if max <= 0 {
		return nil, nil
	}
	rows, err := db.Query(ctx, `
UPDATE webhook_outbox o SET claimed_until = $2
 WHERE (o.run_id, o.seq) IN (
       SELECT run_id, seq FROM webhook_outbox
        WHERE claimed_until IS NULL OR claimed_until < $1
        ORDER BY created_at, run_id, seq
        LIMIT $3
        FOR UPDATE SKIP LOCKED)
RETURNING o.run_id, o.seq, o.org_id, o.event_type, o.created_at`, now, leaseUntil, max)
	if err != nil {
		return nil, fmt.Errorf("claim webhook outbox: %w", err)
	}
	defer rows.Close()
	var out []core.WebhookOutboxRow
	for rows.Next() {
		var r core.WebhookOutboxRow
		var typ string
		if err := rows.Scan(&r.RunID, &r.Seq, &r.OrgID, &typ, &r.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan webhook outbox: %w", err)
		}
		r.EventType = core.RunLogEventType(typ)
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteWebhookOutboxRow removes a fanned-out row. A missing row is a no-op.
func DeleteWebhookOutboxRow(ctx context.Context, db orm.Context, runID string, seq int64) error {
	if _, err := db.Exec(ctx, `DELETE FROM webhook_outbox WHERE run_id = $1 AND seq = $2`, runID, seq); err != nil {
		return fmt.Errorf("delete webhook outbox row: %w", err)
	}
	return nil
}

// WebhookOutboxExtra carries fields on WebhookOutbox that are NOT columns.
// Every field MUST carry the `bun:"-"` tag.
type WebhookOutboxExtra struct {
}
