// forge:deps — consumer-declared interfaces for this package's Deps.

package runlimit

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
)

// Store counts and records service-account run starts.
// store.RunStartLimitExtStore satisfies it.
type Store interface {
	AdmitRunStart(ctx context.Context, a store.RunStartAdmitArgs) (store.RunStartAdmission, error)
	BindRunStart(ctx context.Context, id string, runID string) error
	ReleaseRunStart(ctx context.Context, id string) error
}

// Deps is what Limiter is built from. Plain Deps, not a forge contract
// package: the composition root builds it by hand.
type Deps struct {
	// Store holds the counts. Required.
	Store Store
	// Limits are the deployment's defaults (ApiServerConfig
	// service_account_*); an org's org_run_limits row overrides them. A zero
	// field is that limit's built-in default (Default).
	Limits store.RunStartLimits
	// Now is the clock the windows are measured on. Nil is time.Now.
	// forge:optional-dep
	Now func() time.Time
	// NewID mints an admission's id. Nil is a random UUID.
	// forge:optional-dep
	NewID func() string
}
