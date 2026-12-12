// forge:deps — consumer-declared interfaces for this package's Deps.
// yours: scaffolded once, never touched again — forge will not overwrite this file
// Dependency interfaces; canonical pattern in `forge skill load service-layer`.
package orgfeatures

import (
	"context"

	"github.com/reliant-labs/reliant/internal/store"
)

// Rows reads an org's switch for a feature: an error satisfying
// svcerr.IsNotFound when it was never set. store.OrgFeatureOptInStore
// satisfies it.
type Rows interface {
	GetOrgFeatureOptInByPK(ctx context.Context, orgID string, feature string) (*store.OrgFeatureOptIn, error)
}

// Writes records an org's switch for a feature in one statement (the row as
// stored comes back). store.OrgFeatureOptInExtStore satisfies it.
type Writes interface {
	SetOrgFeatureOptIn(ctx context.Context, orgID, feature string, enabled bool, userID string) (*store.OrgFeatureOptIn, error)
	ListOptedInOrgs(ctx context.Context, feature string) ([]string, error)
}
