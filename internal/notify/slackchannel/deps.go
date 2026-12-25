// forge:deps — consumer-declared interfaces for this package's Deps.
package slackchannel

import (
	"context"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

// Runner runs a catalog action with a credential source: the write ledger's
// wrapper of a *httpaction.Runner.
type Runner interface {
	RunAuthenticated(ctx context.Context, m *reliantv1.IntegrationManifest, a *reliantv1.ActionSpec, params map[string]any, src httpaction.CredentialSource, site httpaction.CallSite) (*httpaction.Result, error)
}

// Connections reads the person's current Slack identities before dispatch.
// Org connections do not identify their notification recipient by SenderID.
type Connections interface {
	List(ctx context.Context, userID, integrationID string) ([]*core.Connection, error)
}

// Actions resolves an action reference; *catalog.Catalog is one.
type Actions interface {
	Resolve(uses string) (*catalog.Action, error)
}
