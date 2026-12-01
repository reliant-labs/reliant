// forge:deps — consumer-declared interfaces for this package's Deps.

package runstart

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
)

// Store holds the run_start_idempotency_keys rows. store.RunStartKeyExtStore
// satisfies it.
type Store interface {
	ClaimRunStartKey(ctx context.Context, a store.RunStartKeyClaimArgs) (store.RunStartKeyClaim, error)
	CompleteRunStartKey(ctx context.Context, userID, key, generation, runID string) (bool, error)
	ReleaseRunStartKey(ctx context.Context, userID, key, generation string) error
}

// Deps is what Keys is built from. Plain Deps, not a forge contract package:
// the composition root and the worker build it by hand.
type Deps struct {
	// Store reads and writes the keys. Required.
	Store Store
	// Now is the clock the lease and the 24-hour window are measured on.
	// Nil is time.Now.
	// forge:optional-dep
	Now func() time.Time
	// NewGeneration mints a key's generation when it (re)binds. Nil is a
	// random UUID.
	// forge:optional-dep
	NewGeneration func() string
}
