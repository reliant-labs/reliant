// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for WebhookEndpoint: Reliant Engine's webhook
// endpoints (internal/webhookout, dev-docs/design/webhooks-out.md). Every
// function takes and returns internal/db/core types.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/lib/pq"
	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

const webhookEndpointColumns = `id, org_id, created_by, url, description, event_types, enabled,
	disabled_reason, disabled_at, failing_since, created_at, updated_at`

func scanWebhookEndpoint(row interface{ Scan(...any) error }) (*core.WebhookEndpoint, error) {
	var (
		e      core.WebhookEndpoint
		types  pq.StringArray
		reason sql.NullString
	)
	if err := row.Scan(&e.ID, &e.OrgID, &e.CreatedBy, &e.URL, &e.Description, &types, &e.Enabled,
		&reason, &e.DisabledAt, &e.FailingSince, &e.CreatedAt, &e.UpdatedAt); err != nil {
		return nil, err
	}
	e.DisabledReason = reason.String
	for _, t := range types {
		e.EventTypes = append(e.EventTypes, core.RunLogEventType(t))
	}
	return &e, nil
}

func webhookEventTypes(types []core.RunLogEventType) []string {
	out := []string{}
	for _, t := range types {
		out = append(out, string(t))
	}
	return out
}

func nullString(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

// InsertWebhookEndpoint creates endpoint e with its first signing secret s, in
// one statement: an endpoint never exists without a secret.
func InsertWebhookEndpoint(ctx context.Context, db orm.Context, e *core.WebhookEndpoint, s *core.WebhookEndpointSecret) error {
	_, err := db.Exec(ctx, `
WITH ep AS (
    INSERT INTO webhook_endpoints (id, org_id, created_by, url, description, event_types, enabled,
                                   disabled_reason, disabled_at, created_at, updated_at)
    VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $10)
    RETURNING id
)
INSERT INTO webhook_endpoint_secrets (id, endpoint_id, org_id, secret_sealed, created_at)
SELECT $11, ep.id, $2, $12, $10 FROM ep`,
		e.ID, e.OrgID, e.CreatedBy, e.URL, e.Description, webhookEventTypes(e.EventTypes), e.Enabled,
		nullString(e.DisabledReason), e.DisabledAt, e.CreatedAt, s.ID, s.SecretSealed)
	if err != nil {
		return fmt.Errorf("insert webhook endpoint: %w", err)
	}
	return nil
}

// LoadWebhookEndpoint reads one endpoint; a missing one is
// core.ErrWebhookEndpointNotFound.
func LoadWebhookEndpoint(ctx context.Context, db orm.Context, id string) (*core.WebhookEndpoint, error) {
	e, err := scanWebhookEndpoint(db.QueryRow(ctx, `SELECT `+webhookEndpointColumns+` FROM webhook_endpoints WHERE id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, core.ErrWebhookEndpointNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("load webhook endpoint: %w", err)
	}
	return e, nil
}

// ListWebhookEndpointsForOrg lists an org's endpoints, oldest first. With
// enabledOnly, only the enabled ones.
func ListWebhookEndpointsForOrg(ctx context.Context, db orm.Context, orgID string, enabledOnly bool) ([]*core.WebhookEndpoint, error) {
	rows, err := db.Query(ctx, `SELECT `+webhookEndpointColumns+` FROM webhook_endpoints
WHERE org_id = $1 AND (NOT $2 OR enabled) ORDER BY created_at, id`, orgID, enabledOnly)
	if err != nil {
		return nil, fmt.Errorf("list webhook endpoints: %w", err)
	}
	defer rows.Close()
	var out []*core.WebhookEndpoint
	for rows.Next() {
		e, err := scanWebhookEndpoint(rows)
		if err != nil {
			return nil, fmt.Errorf("scan webhook endpoint: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// SaveWebhookEndpoint writes e's mutable fields (url, description, event
// types, enabled and why not, the failure streak) and stamps updated_at. A
// missing endpoint is core.ErrWebhookEndpointNotFound.
func SaveWebhookEndpoint(ctx context.Context, db orm.Context, e *core.WebhookEndpoint) error {
	res, err := db.Exec(ctx, `
UPDATE webhook_endpoints SET url = $2, description = $3, event_types = $4, enabled = $5,
       disabled_reason = $6, disabled_at = $7, failing_since = $8, updated_at = $9
 WHERE id = $1`,
		e.ID, e.URL, e.Description, webhookEventTypes(e.EventTypes), e.Enabled,
		nullString(e.DisabledReason), e.DisabledAt, e.FailingSince, e.UpdatedAt)
	if err != nil {
		return fmt.Errorf("save webhook endpoint: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return core.ErrWebhookEndpointNotFound
	}
	return nil
}

// RemoveWebhookEndpoint deletes an endpoint with its secrets and its delivery
// log (ON DELETE CASCADE). A missing endpoint is
// core.ErrWebhookEndpointNotFound.
func RemoveWebhookEndpoint(ctx context.Context, db orm.Context, id string) error {
	res, err := db.Exec(ctx, `DELETE FROM webhook_endpoints WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete webhook endpoint: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return core.ErrWebhookEndpointNotFound
	}
	return nil
}

// MarkWebhookEndpointAttempt records an attempt's outcome on its endpoint's
// failure streak: a success ends it, a failure starts it unless one is
// already running.
func MarkWebhookEndpointAttempt(ctx context.Context, db orm.Context, id string, succeeded bool, at time.Time) error {
	_, err := db.Exec(ctx, `
UPDATE webhook_endpoints
   SET failing_since = CASE WHEN $2 THEN NULL ELSE COALESCE(failing_since, $3) END
 WHERE id = $1 AND (CASE WHEN $2 THEN failing_since IS NOT NULL ELSE failing_since IS NULL END)`,
		id, succeeded, at)
	if err != nil {
		return fmt.Errorf("mark webhook endpoint attempt: %w", err)
	}
	return nil
}

// DisableFailingWebhookEndpoint disables endpoint id because it has failed
// every attempt since `since` (its failure streak started at or before it), and
// returns it. It returns nil, nil when the endpoint is already disabled, is
// missing, or has succeeded since: only the first caller disables it.
func DisableFailingWebhookEndpoint(ctx context.Context, db orm.Context, id string, since, at time.Time) (*core.WebhookEndpoint, error) {
	e, err := scanWebhookEndpoint(db.QueryRow(ctx, `
UPDATE webhook_endpoints
   SET enabled = false, disabled_reason = 'failing', disabled_at = $3, updated_at = $3
 WHERE id = $1 AND enabled AND failing_since IS NOT NULL AND failing_since <= $2
RETURNING `+webhookEndpointColumns, id, since, at))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("disable failing webhook endpoint: %w", err)
	}
	return e, nil
}

// WebhookEndpointExtra carries fields on WebhookEndpoint that are NOT columns.
// Every field MUST carry the `bun:"-"` tag.
type WebhookEndpointExtra struct {
}
