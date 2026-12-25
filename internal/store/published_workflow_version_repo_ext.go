// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// The custom-query seam for PublishedWorkflowVersion: the immutable versions
// of the published workflow catalog (internal/workflowcatalog). A version row
// is inserted once and only ever updated to deprecate it. Every function
// takes and returns internal/db/core types.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// InsertPublishedWorkflowVersion stores a new version. The (org, name,
// version) must be new: the caller allocated it under the workflow's row lock
// (LockPublishedWorkflow).
func InsertPublishedWorkflowVersion(ctx context.Context, db orm.Context, v *core.PublishedWorkflowVersion) error {
	row, err := publishedVersionRow(v)
	if err != nil {
		return err
	}
	if err := CreatePublishedWorkflowVersion(ctx, db, row); err != nil {
		return fmt.Errorf("store version %d of published workflow %q: %w", v.Version, v.Name, err)
	}
	return nil
}

// GetPublishedWorkflowVersion is one version of an org's published workflow;
// nil when there is none.
func GetPublishedWorkflowVersion(ctx context.Context, db orm.Context, orgID, name string, version int) (*core.PublishedWorkflowVersion, error) {
	rows, err := ListPublishedWorkflowVersion(ctx, db,
		orm.WhereEq(PublishedWorkflowVersionFieldOrgID, orgID),
		orm.WhereEq(PublishedWorkflowVersionFieldName, name),
		orm.WhereEq(PublishedWorkflowVersionFieldVersion, version),
		orm.WithLimit(1))
	if err != nil {
		return nil, fmt.Errorf("read version %d of published workflow %q: %w", version, name, err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return publishedVersionOf(rows[0])
}

// GetPublishedWorkflowVersionRow is a version by its id, with no org check:
// the run-time read of a catalog pin (catalogpin.Service.GetPinnedProjectCatalog), whose
// id only the server ever hands out. nil when there is none.
func GetPublishedWorkflowVersionRow(ctx context.Context, db orm.Context, id string) (*PublishedWorkflowVersion, error) {
	row, err := GetPublishedWorkflowVersionByID(ctx, db, id)
	if errors.Is(err, svcerr.ErrNotFound) || svcerr.IsNotFound(err) || errors.Is(err, orm.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return row, nil
}

// GetNewestActivePublishedWorkflowVersion is the newest version of an org's
// published workflow that is not deprecated: what a bare name resolves to.
// nil when every version is deprecated, or there is none.
func GetNewestActivePublishedWorkflowVersion(ctx context.Context, db orm.Context, orgID, name string) (*core.PublishedWorkflowVersion, error) {
	rows, err := ListPublishedWorkflowVersion(ctx, db,
		orm.WhereEq(PublishedWorkflowVersionFieldOrgID, orgID),
		orm.WhereEq(PublishedWorkflowVersionFieldName, name),
		orm.WhereIsNull(PublishedWorkflowVersionFieldDeprecatedAt),
		orm.WithOrderBy(PublishedWorkflowVersionFieldVersion, orm.Desc),
		orm.WithLimit(1))
	if err != nil {
		return nil, fmt.Errorf("read the newest version of published workflow %q: %w", name, err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return publishedVersionOf(rows[0])
}

// FindPublishedWorkflowVersionByIdempotencyKey is the version an org's
// publish with this idempotency key returned at or after since (created, or
// found holding its content); nil when none.
func FindPublishedWorkflowVersionByIdempotencyKey(ctx context.Context, db orm.Context, orgID, key string, since time.Time) (*core.PublishedWorkflowVersion, error) {
	var versionID string
	err := db.QueryRow(ctx, `
SELECT version_id FROM published_workflow_publish_keys
 WHERE org_id = $1 AND idempotency_key = $2 AND created_at >= $3`, orgID, key, since).Scan(&versionID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the publish of idempotency key %q: %w", key, err)
	}
	row, err := GetPublishedWorkflowVersionRow(ctx, db, versionID)
	if err != nil {
		return nil, fmt.Errorf("read the version idempotency key %q published: %w", key, err)
	}
	if row == nil {
		return nil, nil
	}
	return publishedVersionOf(row)
}

// RecordPublishedWorkflowPublishKey records that an org's publish with this
// idempotency key returned versionID at at. A key last used before since
// (outside its window) is taken over; one used since keeps its version.
func RecordPublishedWorkflowPublishKey(ctx context.Context, db orm.Context, orgID, key, versionID string, at, since time.Time) error {
	_, err := db.Exec(ctx, `
INSERT INTO published_workflow_publish_keys (org_id, idempotency_key, version_id, created_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT (org_id, idempotency_key) DO UPDATE
   SET version_id = EXCLUDED.version_id, created_at = EXCLUDED.created_at
 WHERE published_workflow_publish_keys.created_at < $5`, orgID, key, versionID, at, since)
	if err != nil {
		return fmt.Errorf("record the publish of idempotency key %q: %w", key, err)
	}
	return nil
}

// ListPublishedWorkflowVersions is an org's published workflow's versions,
// newest first, below beforeVersion when it is > 0, at most limit of them.
func ListPublishedWorkflowVersions(ctx context.Context, db orm.Context, orgID, name string, beforeVersion, limit int) ([]*core.PublishedWorkflowVersion, error) {
	opts := []orm.QueryOption{
		orm.WhereEq(PublishedWorkflowVersionFieldOrgID, orgID),
		orm.WhereEq(PublishedWorkflowVersionFieldName, name),
		orm.WithOrderBy(PublishedWorkflowVersionFieldVersion, orm.Desc),
		orm.WithLimit(limit),
	}
	if beforeVersion > 0 {
		opts = append(opts, orm.WhereLt(PublishedWorkflowVersionFieldVersion, beforeVersion))
	}
	rows, err := ListPublishedWorkflowVersion(ctx, db, opts...)
	if err != nil {
		return nil, fmt.Errorf("list versions of published workflow %q: %w", name, err)
	}
	out := make([]*core.PublishedWorkflowVersion, 0, len(rows))
	for _, r := range rows {
		v, err := publishedVersionOf(r)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// DeprecatePublishedWorkflowVersion marks a version deprecated, once: a
// version already deprecated keeps its first deprecation. changed is false
// when it already was, or there is no such version.
func DeprecatePublishedWorkflowVersion(ctx context.Context, db orm.Context, orgID, name string, version int, by, reason string, at time.Time) (changed bool, err error) {
	res, err := db.Exec(ctx, `
UPDATE published_workflow_versions
SET deprecated_at = $1, deprecated_by = $2, deprecation_reason = NULLIF($3, '')
WHERE org_id = $4 AND name = $5 AND version = $6 AND deprecated_at IS NULL`,
		at, by, reason, orgID, name, version)
	if err != nil {
		return false, fmt.Errorf("deprecate version %d of published workflow %q: %w", version, name, err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func publishedVersionRow(v *core.PublishedWorkflowVersion) (*PublishedWorkflowVersion, error) {
	row := &PublishedWorkflowVersion{
		ID: v.ID, OrgID: v.OrgID, Name: v.Name, Version: int32(v.Version),
		BundleHash: v.BundleHash, WorkflowsJSON: v.WorkflowsJSON, PresetsJSON: v.PresetsJSON,
		SizeBytes: int32(v.SizeBytes), Description: nonEmpty(v.Description),
		IdempotencyKey: nonEmpty(v.IdempotencyKey), PublishedBy: v.PublishedBy, CreatedAt: v.CreatedAt,
	}
	if len(v.MachineRequirements) > 0 {
		encoded, err := json.Marshal(v.MachineRequirements)
		if err != nil {
			return nil, err
		}
		s := string(encoded)
		row.MachineRequirementsJSON = &s
	}
	return row, nil
}

func publishedVersionOf(r *PublishedWorkflowVersion) (*core.PublishedWorkflowVersion, error) {
	v := &core.PublishedWorkflowVersion{
		ID: r.ID, OrgID: r.OrgID, Name: r.Name, Version: int(r.Version),
		BundleHash: r.BundleHash, WorkflowsJSON: r.WorkflowsJSON, PresetsJSON: r.PresetsJSON,
		SizeBytes: int(r.SizeBytes), Description: deref(r.Description), IdempotencyKey: deref(r.IdempotencyKey),
		PublishedBy: r.PublishedBy, CreatedAt: r.CreatedAt, DeprecatedAt: r.DeprecatedAt,
		DeprecatedBy: deref(r.DeprecatedBy), DeprecationReason: deref(r.DeprecationReason),
	}
	if r.MachineRequirementsJSON != nil && *r.MachineRequirementsJSON != "" {
		if err := json.Unmarshal([]byte(*r.MachineRequirementsJSON), &v.MachineRequirements); err != nil {
			return nil, fmt.Errorf("read the machine requirements of published workflow version %s: %w", r.ID, err)
		}
	}
	return v, nil
}

// PublishedWorkflowVersionExtra carries fields on PublishedWorkflowVersion
// that are NOT columns. Every field MUST carry the `bun:"-"` tag.
type PublishedWorkflowVersionExtra struct {
}
