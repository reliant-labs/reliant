// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from its Deps; mock_gen.go mocks them.
package catalog

import (
	"context"

	"github.com/reliant-labs/reliant/internal/featuregate"
)

// Gate is the part of featuregate.Gate that this package uses through Deps.Gate:
// declared here, by its consumer, so the package knows only what it uses
// (forge fix narrow-deps). Add a method when the package calls one.
type Gate interface {
	AllowedForUser(ctx context.Context, f featuregate.Feature, userID string) (bool, error)
}
