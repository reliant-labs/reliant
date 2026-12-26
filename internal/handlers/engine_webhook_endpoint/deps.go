// forge:deps — consumer-declared interfaces for this package's Deps.
package engine_webhook_endpoint

import (
	"context"

	"github.com/reliant-labs/reliant/internal/featuregate"
)

// ActingOrgs resolves the org a request acts in.
type ActingOrgs interface {
	ActingOrg(ctx context.Context, userID, requested string) (string, error)
}

// Gate is the part of featuregate.Gate that this package uses through Deps.Gate:
// declared here, by its consumer, so the package knows only what it uses
// (forge fix narrow-deps). Add a method when the package calls one.
type Gate interface {
	Allowed(ctx context.Context, f featuregate.Feature, userID string, orgID string) (bool, error)
}
