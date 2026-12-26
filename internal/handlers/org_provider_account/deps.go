// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from its Deps; mock_gen.go mocks them.
package org_provider_account

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// Seats is the part of seatmatch.Service that this package uses through Deps.Seats:
// declared here, by its consumer, so the package knows only what it uses
// (forge fix narrow-deps). Add a method when the package calls one.
type Seats interface {
	MatchWorkspace(ctx context.Context, w core.OrgProviderWorkspace) (int, error)
}
