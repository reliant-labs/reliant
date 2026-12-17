// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from its Deps; mock_gen.go mocks them.
package engine_workflow

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/workflowcatalog"
)

// Catalog is the part of workflowcatalog.Service that this package uses through Deps.Catalog:
// declared here, by its consumer, so the package knows only what it uses
// (forge fix narrow-deps). Add a method when the package calls one.
type Catalog interface {
	Deprecate(ctx context.Context, userID string, orgID string, name string, version int, reason string) (*core.PublishedWorkflowVersion, error)
	Get(ctx context.Context, userID string, orgID string, ref string) (*workflowcatalog.VersionDetail, error)
	List(ctx context.Context, userID string, orgID string, pageToken string, pageSize int) ([]*workflowcatalog.WorkflowSummary, string, error)
	Promote(ctx context.Context, userID string, orgID string, name string, version int, label string) (previous int, err error)
	Publish(ctx context.Context, userID string, req workflowcatalog.PublishRequest) (*workflowcatalog.PublishResult, error)
	Validate(ctx context.Context, userID string, orgID string, name string, bundle workflowcatalog.Bundle) (*workflowcatalog.Validation, error)
}

// Gate is the part of featuregate.Gate that this package uses through Deps.Gate:
// declared here, by its consumer, so the package knows only what it uses
// (forge fix narrow-deps). Add a method when the package calls one.
type Gate interface {
	Allowed(ctx context.Context, f featuregate.Feature, userID string, orgID string) (bool, error)
}
