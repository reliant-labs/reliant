// forge:deps — consumer-declared interfaces for this package's Deps.
package workflowcatalog

import (
	"context"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/gitcredentialclient"
)

// Workflows reads and locks the catalog's workflow rows.
// store.PublishedWorkflowExtStore satisfies it.
type Workflows interface {
	LockPublishedWorkflowOrg(ctx context.Context, orgID string) error
	LockPublishedWorkflow(ctx context.Context, orgID, name, by string) (*core.PublishedWorkflow, bool, error)
	SetPublishedWorkflowLatestVersion(ctx context.Context, orgID, name string, version int) error
	GetPublishedWorkflow(ctx context.Context, orgID, name string) (*core.PublishedWorkflow, error)
	ListPublishedWorkflows(ctx context.Context, orgID, afterName string, limit int) ([]*core.PublishedWorkflow, error)
	CountPublishedWorkflows(ctx context.Context, orgID string) (int, error)
}

// Versions reads and writes the catalog's immutable versions.
// store.PublishedWorkflowVersionExtStore satisfies it.
type Versions interface {
	InsertPublishedWorkflowVersion(ctx context.Context, v *core.PublishedWorkflowVersion) error
	GetPublishedWorkflowVersion(ctx context.Context, orgID, name string, version int) (*core.PublishedWorkflowVersion, error)
	GetNewestActivePublishedWorkflowVersion(ctx context.Context, orgID, name string) (*core.PublishedWorkflowVersion, error)
	FindPublishedWorkflowVersionByIdempotencyKey(ctx context.Context, orgID, key string, since time.Time) (*core.PublishedWorkflowVersion, error)
	RecordPublishedWorkflowPublishKey(ctx context.Context, orgID, key, versionID string, at, since time.Time) error
	ListPublishedWorkflowVersions(ctx context.Context, orgID, name string, beforeVersion, limit int) ([]*core.PublishedWorkflowVersion, error)
	DeprecatePublishedWorkflowVersion(ctx context.Context, orgID, name string, version int, by, reason string, at time.Time) (bool, error)
}

// Labels reads and moves the catalog's promote labels.
// store.PublishedWorkflowLabelExtStore satisfies it.
type Labels interface {
	SetPublishedWorkflowLabel(ctx context.Context, orgID, name, label string, version int, by string, at time.Time) (int, error)
	GetPublishedWorkflowLabel(ctx context.Context, orgID, name, label string) (*core.PublishedWorkflowLabel, error)
	ListPublishedWorkflowLabels(ctx context.Context, orgID, name string) ([]*core.PublishedWorkflowLabel, error)
}

// Transactor runs fn in one transaction; the stores called with the ctx fn
// receives join it. *orm.Client satisfies it.
type Transactor interface {
	RunTx(ctx context.Context, policy orm.TxPolicy, fn func(ctx context.Context) error) error
}

// Orgs is the org a request acts in: the credential's org for a machine
// token (an app key acts in exactly one), else the named org once the caller
// is verified a live member of it, else the caller's default org.
// *orgs.Resolver satisfies it (ActingOrg).
type Orgs interface {
	ActingOrg(ctx context.Context, userID, requested string) (string, error)
}

// OrgConnections checks a connection a published workflow names for an
// agent's integration tools (named_connections.go): nil when it is an active
// connection of orgID that userID may use as a live member, never a person's
// own. *connections.Resolver satisfies it.
type OrgConnections interface {
	OrgConnectionUsable(ctx context.Context, userID, orgID string, ref connections.Ref) error
}

// OrgGitHubApps names an org's linked GitHub App installations, for a
// published workflow that names one as an agent's GitHub connection.
type OrgGitHubApps interface {
	ListOrgGitHubInstallations(ctx context.Context, orgID string) ([]gitcredentialclient.OrgInstallation, error)
}
