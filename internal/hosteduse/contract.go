// Package hosteduse gives live fixed Action activities one-use, request-bound
// authority to ask the hosted controller to execute HTTP. It never reads a
// hosted secret. The controller receives only an opaque ticket and redeems it
// through the API; caller-supplied ownership is never accepted.
//
// Built by internal/app's worker providers (providers_worker.go): two
// instances from one Deps (New = action executor, NewResolver = secret
// resolver), and a bad hosted_actions_url degrades the feature instead of
// failing startup.
//
//forge:provided
package hosteduse

import (
	"context"
	"net/http"
	"time"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/stepsecrets"
	"github.com/reliant-labs/reliant/pkg/hostedhttp"
)

// Service is the fixed activity's issuer and remote execution boundary.
type Service interface {
	Issue(ctx context.Context, runID, nodeID, grantID string, req hostedhttp.Request) (string, error)
	ExecuteAction(ctx context.Context, runID, nodeID, grantID string, req hostedhttp.Request) (*hostedhttp.Result, error)
	ResolveSecrets(ctx context.Context, runID, nodeID string, refs []stepsecrets.Ref) (map[stepsecrets.Ref]string, error)
}

// Store persists ticket authority derived from active runs and atomically
// redeems an exact match. A nil redemption or false insertion is a denial.
type Store interface {
	CreateHostedHTTPActionTicket(context.Context, core.HostedHTTPActionTicket) (bool, error)
	RedeemHostedHTTPActionTicket(context.Context, string, string, string) (*core.HostedHTTPActionTicket, error)
	// GetRunDefinitionProvenance is what the run's root load recorded about
	// the definition it resolved, read before a secret is resolved for it.
	GetRunDefinitionProvenance(ctx context.Context, runID string) (*core.RunDefinitionProvenance, error)
}

// Deps configures the durable store and separately authenticated controller hop.
type Deps struct {
	Store Store
	// Worker is the worker's config: hosted_actions_url
	// (RELIANT_WORKER_HOSTED_ACTIONS_URL) is the private controller's
	// endpoint, and hosted_actions_ca_file
	// (RELIANT_WORKER_HOSTED_ACTIONS_CA_FILE), when set, a dedicated PEM
	// trust bundle for it, re-read on each new TLS connection to follow
	// projected CA updates.
	Worker *configv1.WorkerConfig
	Sign   func() (string, error)
	// HTTPClient is optional; the client is copied and redirects disabled.
	//forge:optional-dep
	HTTPClient *http.Client
}

// RedeemRequest names the exact authority the controller intends to consume.
type RedeemRequest struct {
	TicketID string `json:"ticket_id"`
	// GrantID is empty on the access-list path. A ticket redeems only with the
	// grant id it was issued with, so the two paths cannot be confused.
	GrantID       string `json:"grant_id,omitempty"`
	RequestSHA256 string `json:"request_sha256"`
}

// Metadata is trusted persisted run identity. WorkflowID is a runtime execution
// ID, not a stable definition ID; name+project+owner and node bind the grant.
// This contract does not attest an immutable workflow source snapshot.
type Metadata struct {
	OwnerUserID  string    `json:"owner_user_id"`
	ProjectID    string    `json:"project_id"`
	WorkflowID   string    `json:"workflow_id"`
	WorkflowName string    `json:"workflow_name"`
	NodeID       string    `json:"node_id"`
	RunID        string    `json:"run_id"`
	ExpiresAt    time.Time `json:"expires_at"`
}
