// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for WebhookDeliveryAttempt: every HTTP attempt
// of a webhook delivery (internal/webhookout). RecordWebhookDeliveryAttempt
// (webhook_delivery_repo_ext.go) writes them.
package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// ListWebhookDeliveryAttempts returns the latest perDelivery attempts of each
// of deliveryIDs, newest first within each delivery.
func ListWebhookDeliveryAttempts(ctx context.Context, db orm.Context, deliveryIDs []string, perDelivery int) ([]core.WebhookDeliveryAttempt, error) {
	if len(deliveryIDs) == 0 || perDelivery <= 0 {
		return nil, nil
	}
	rows, err := db.Query(ctx, `
SELECT delivery_id, attempt, attempted_at, status_code, latency_ms, error, succeeded FROM (
    SELECT a.delivery_id, a.attempt, a.attempted_at, a.status_code, a.latency_ms, a.error, a.succeeded,
           row_number() OVER (PARTITION BY a.delivery_id ORDER BY a.attempt DESC) AS rn
      FROM webhook_delivery_attempts a
     WHERE a.delivery_id = ANY($1::text[])
) t WHERE rn <= $2
ORDER BY delivery_id, attempt DESC`, deliveryIDs, perDelivery)
	if err != nil {
		return nil, fmt.Errorf("list webhook delivery attempts: %w", err)
	}
	defer rows.Close()
	var out []core.WebhookDeliveryAttempt
	for rows.Next() {
		var (
			a       core.WebhookDeliveryAttempt
			code    sql.NullInt32
			attempt int32
			latency int32
			msg     sql.NullString
		)
		if err := rows.Scan(&a.DeliveryID, &attempt, &a.AttemptedAt, &code, &latency, &msg, &a.Succeeded); err != nil {
			return nil, fmt.Errorf("scan webhook delivery attempt: %w", err)
		}
		a.Attempt, a.LatencyMs, a.Error = int(attempt), int(latency), msg.String
		if code.Valid {
			v := int(code.Int32)
			a.StatusCode = &v
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// WebhookDeliveryAttemptExtra carries fields on WebhookDeliveryAttempt that
// are NOT columns. Every field MUST carry the `bun:"-"` tag.
type WebhookDeliveryAttemptExtra struct {
}
