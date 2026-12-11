// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for OrgFeatureOptIn: an org admin's switch
// for a self-serve feature (internal/orgfeatures is its one reader and
// writer).
package store

import (
	"context"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"
)

// SetOrgFeatureOptIn records enabled as orgID's switch for feature, set by
// userID now: one statement, so two admins flipping it at once leave one of
// their answers whole. created_at is kept from the first write. It returns
// the row as stored.
func SetOrgFeatureOptIn(ctx context.Context, db orm.Context, orgID, feature string, enabled bool, userID string) (*OrgFeatureOptIn, error) {
	row := &OrgFeatureOptIn{}
	err := db.QueryRow(ctx, `INSERT INTO org_feature_opt_ins (org_id, feature, enabled, updated_by)
VALUES ($1, $2, $3, $4)
ON CONFLICT (org_id, feature) DO UPDATE
SET enabled = EXCLUDED.enabled, updated_by = EXCLUDED.updated_by, updated_at = now()
RETURNING org_id, feature, enabled, updated_by, created_at, updated_at`,
		orgID, feature, enabled, userID,
	).Scan(&row.OrgID, &row.Feature, &row.Enabled, &row.UpdatedBy, &row.CreatedAt, &row.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("set org feature opt-in: %w", err)
	}
	return row, nil
}

// OrgFeatureOptInExtra carries fields on OrgFeatureOptIn that are NOT columns — computed
// values, transient state, anything derived rather than stored. Every field
// MUST carry the `bun:"-"` tag.
type OrgFeatureOptInExtra struct {
}
