// forge:deps — consumer-declared interfaces for this package's Deps.
package engineusage

import (
	"context"

	"github.com/reliant-labs/reliant/internal/controlplane"
)

// UsageReader reads one page of an org's run-attributed usage from
// control-plane (EngineMeteringInternalService.GetEngineUsage).
// controlplane.Service satisfies it.
type UsageReader interface {
	GetEngineUsage(ctx context.Context, q controlplane.EngineUsageQuery) (controlplane.EngineUsagePage, error)
}

// RunNames names runs by their workflow: the workflow name of each id that
// is a root run of orgID, and nothing for any other id.
// store.WorkflowExtStore satisfies it.
type RunNames interface {
	RootWorkflowNamesInOrg(ctx context.Context, orgID string, runIDs []string) (map[string]string, error)
}

// CallerOrgs is the org a person acts in when nothing names one.
// *orgs.Resolver satisfies it.
type CallerOrgs interface {
	DefaultOrg(ctx context.Context, userID string) (string, error)
}
