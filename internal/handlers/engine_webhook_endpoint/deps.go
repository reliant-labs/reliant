// forge:deps — consumer-declared interfaces for this package's Deps.
package engine_webhook_endpoint

import "context"

// ActingOrgs resolves the org a request acts in.
type ActingOrgs interface {
	ActingOrg(ctx context.Context, userID, requested string) (string, error)
}
