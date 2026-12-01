// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for WebhookEndpointSecret: the sealed signing
// secrets of webhook endpoints (internal/webhookout). Every function takes and
// returns internal/db/core types; the plaintext never reaches this package.
package store

import (
	"context"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// RotateWebhookEndpointSecret makes s its endpoint's current secret, in one
// statement. The secret that was current stays active until overlapUntil, so a
// receiver can move to the new one with no failed verification; any secret
// still in an earlier rotation's overlap expires at now. So at most two are
// active: the new one, and the one it replaced until overlapUntil.
func RotateWebhookEndpointSecret(ctx context.Context, db orm.Context, s *core.WebhookEndpointSecret, overlapUntil, now time.Time) error {
	_, err := db.Exec(ctx, `
WITH old AS (
    UPDATE webhook_endpoint_secrets
       SET expires_at = CASE WHEN expires_at IS NULL THEN $5::timestamptz ELSE $4::timestamptz END
     WHERE endpoint_id = $2 AND (expires_at IS NULL OR expires_at > $4::timestamptz)
)
INSERT INTO webhook_endpoint_secrets (id, endpoint_id, org_id, secret_sealed, created_at)
VALUES ($1, $2, $3, $6, $4)`,
		s.ID, s.EndpointID, s.OrgID, now, overlapUntil, s.SecretSealed)
	if err != nil {
		return fmt.Errorf("rotate webhook endpoint secret: %w", err)
	}
	return nil
}

// ListActiveWebhookEndpointSecrets returns the secrets of endpointID that sign
// at now (no expiry, or one after now), newest first.
func ListActiveWebhookEndpointSecrets(ctx context.Context, db orm.Context, endpointID string, now time.Time) ([]core.WebhookEndpointSecret, error) {
	rows, err := db.Query(ctx, `
SELECT id, endpoint_id, org_id, secret_sealed, created_at, expires_at
  FROM webhook_endpoint_secrets
 WHERE endpoint_id = $1 AND (expires_at IS NULL OR expires_at > $2)
 ORDER BY created_at DESC, id DESC`, endpointID, now)
	if err != nil {
		return nil, fmt.Errorf("list webhook endpoint secrets: %w", err)
	}
	defer rows.Close()
	var out []core.WebhookEndpointSecret
	for rows.Next() {
		var s core.WebhookEndpointSecret
		if err := rows.Scan(&s.ID, &s.EndpointID, &s.OrgID, &s.SecretSealed, &s.CreatedAt, &s.ExpiresAt); err != nil {
			return nil, fmt.Errorf("scan webhook endpoint secret: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// WebhookEndpointSecretExtra carries fields on WebhookEndpointSecret that are
// NOT columns. Every field MUST carry the `bun:"-"` tag.
type WebhookEndpointSecretExtra struct {
}
