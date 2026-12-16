// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// The custom-query seam for PublishedWorkflow: one row per (org, name) of the
// published workflow catalog (internal/workflowcatalog), holding the newest
// version number. Every function takes and returns internal/db/core types.
package store

import (
	"context"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// LockPublishedWorkflowOrg serializes an org's publishes until the caller's
// transaction ends (a transaction-scoped advisory lock): what keeps an
// idempotency key, which spans every name of the org, and the org's workflow
// count limit exact under concurrent publishes.
func LockPublishedWorkflowOrg(ctx context.Context, db orm.Context, orgID string) error {
	if _, err := db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "published_workflows:"+orgID); err != nil {
		return fmt.Errorf("lock the org's workflow catalog: %w", err)
	}
	return nil
}

// LockPublishedWorkflow creates an org's published workflow row when it is
// new and returns it locked FOR UPDATE until the caller's transaction ends:
// the lock that serializes publishes of one name, so version numbers are
// allocated without gaps or races. created is true when the row is new.
func LockPublishedWorkflow(ctx context.Context, db orm.Context, orgID, name, by string) (w *core.PublishedWorkflow, created bool, err error) {
	res, err := db.Exec(ctx, `
INSERT INTO published_workflows (org_id, name, latest_version, created_by)
VALUES ($1, $2, 0, $3)
ON CONFLICT (org_id, name) DO NOTHING`, orgID, name, by)
	if err != nil {
		return nil, false, fmt.Errorf("create published workflow %q: %w", name, err)
	}
	if n, err := res.RowsAffected(); err == nil && n > 0 {
		created = true
	}
	var row PublishedWorkflow
	if err := db.Bun().NewRaw(`
SELECT org_id, name, latest_version, created_by, created_at, updated_at
FROM published_workflows WHERE org_id = ? AND name = ? FOR UPDATE`, orgID, name).Scan(ctx, &row); err != nil {
		return nil, false, fmt.Errorf("lock published workflow %q: %w", name, err)
	}
	return publishedWorkflowOf(&row), created, nil
}

// SetPublishedWorkflowLatestVersion records version as the newest of an
// org's published workflow (under LockPublishedWorkflow's lock).
func SetPublishedWorkflowLatestVersion(ctx context.Context, db orm.Context, orgID, name string, version int) error {
	if _, err := db.Exec(ctx, `
UPDATE published_workflows SET latest_version = $1, updated_at = CURRENT_TIMESTAMP
WHERE org_id = $2 AND name = $3`, version, orgID, name); err != nil {
		return fmt.Errorf("advance published workflow %q to version %d: %w", name, version, err)
	}
	return nil
}

// GetPublishedWorkflow is an org's published workflow; nil when there is
// none, or no version of it was ever stored.
func GetPublishedWorkflow(ctx context.Context, db orm.Context, orgID, name string) (*core.PublishedWorkflow, error) {
	rows, err := ListPublishedWorkflow(ctx, db,
		orm.WhereEq(PublishedWorkflowFieldOrgID, orgID),
		orm.WhereEq(PublishedWorkflowFieldName, name),
		orm.WhereGt(PublishedWorkflowFieldLatestVersion, 0),
		orm.WithLimit(1))
	if err != nil {
		return nil, fmt.Errorf("read published workflow %q: %w", name, err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return publishedWorkflowOf(rows[0]), nil
}

// ListPublishedWorkflows is an org's published workflows by name, after
// afterName when it is not empty, at most limit of them.
func ListPublishedWorkflows(ctx context.Context, db orm.Context, orgID, afterName string, limit int) ([]*core.PublishedWorkflow, error) {
	opts := []orm.QueryOption{
		orm.WhereEq(PublishedWorkflowFieldOrgID, orgID),
		orm.WhereGt(PublishedWorkflowFieldLatestVersion, 0),
		orm.WithOrderBy(PublishedWorkflowFieldName, orm.Asc),
		orm.WithLimit(limit),
	}
	if afterName != "" {
		opts = append(opts, orm.WhereGt(PublishedWorkflowFieldName, afterName))
	}
	rows, err := ListPublishedWorkflow(ctx, db, opts...)
	if err != nil {
		return nil, fmt.Errorf("list published workflows: %w", err)
	}
	out := make([]*core.PublishedWorkflow, len(rows))
	for i, r := range rows {
		out[i] = publishedWorkflowOf(r)
	}
	return out, nil
}

// CountPublishedWorkflows is how many workflows an org has published.
func CountPublishedWorkflows(ctx context.Context, db orm.Context, orgID string) (int, error) {
	n, err := CountPublishedWorkflow(ctx, db,
		orm.WhereEq(PublishedWorkflowFieldOrgID, orgID),
		orm.WhereGt(PublishedWorkflowFieldLatestVersion, 0))
	if err != nil {
		return 0, fmt.Errorf("count published workflows: %w", err)
	}
	return int(n), nil
}

func publishedWorkflowOf(r *PublishedWorkflow) *core.PublishedWorkflow {
	return &core.PublishedWorkflow{
		OrgID: r.OrgID, Name: r.Name, LatestVersion: int(r.LatestVersion),
		CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

// nonEmpty is s, or nil when it is empty.
func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// PublishedWorkflowExtra carries fields on PublishedWorkflow that are NOT
// columns. Every field MUST carry the `bun:"-"` tag.
type PublishedWorkflowExtra struct {
}
