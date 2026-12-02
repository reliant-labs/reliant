// forge:deps — consumer-declared interfaces for this package's Deps.
package engineadmission

import (
	"context"

	"github.com/reliant-labs/reliant/internal/controlplane"
)

// Admitter asks control-plane whether an org may start an Engine run.
// controlplane.Service satisfies it.
type Admitter interface {
	AdmitEngineRun(ctx context.Context, orgID string) (controlplane.EngineAdmission, error)
}
