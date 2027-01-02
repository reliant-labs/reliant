package connection

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	reliantv1connect "github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/connectiongrants"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/gitcredentialclient"
)

// Deps holds dependencies for the connection service. The composition graph
// constructs it (internal/app/compose.go). The rpc methods on *Service are
// where this service's logic lives; see the forge `api` / `services` skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config

	// Connections owns every connection: the sealed credentials, the OAuth
	// broker and the audit trail. The handlers validate the wire, extract
	// the caller, convert and map errors; no rpc returns a secret value.
	Connections Connections

	// Chats reads the chats a connection's history names, to tell the caller
	// which of them they may open.
	Chats Chats

	// OrgGitHubApps lists the GitHub App installations an org has linked at
	// control-plane, which ListConnections shows the org's members as the
	// org's GitHub connections (org-sharing.md §7.1). Unset (self-hosted, no
	// control plane) shows none.
	//
	// forge:optional-dep
	OrgGitHubApps OrgGitHubApps

	// Grants decides who may use a host-pinned connection: its grants, the
	// access requests, and the digest an administrator reviews. Unset, every
	// grant rpc is refused as unavailable.
	//
	// forge:optional-dep
	Grants Grants

	// Gate decides whether ListIntegrations lists an integration gated
	// behind a feature (IntegrationManifest.feature): only to a member of an
	// org entitled to it (the org the request names, else any of the
	// caller's). Unset, no gated integration is listed.
	//
	// forge:optional-dep
	Gate featuregate.Gate
}

// OrgGitHubApps is the slice of control-plane's git credential service that
// names an org's linked installations. gitcredentialclient's client satisfies
// it.
type OrgGitHubApps interface {
	ListOrgGitHubInstallations(ctx context.Context, orgID string) ([]gitcredentialclient.OrgInstallation, error)
}

// Chats is the slice of store.ChatExtStore the history reads.
type Chats interface {
	ListChatRowsByID(ctx context.Context, ids []string) (map[string]*core.ChatRow, error)
}

// Grants is the slice of *connectiongrants.Service the grant rpcs serve.
type Grants interface {
	ListGrants(ctx context.Context, a connectiongrants.Access, connectionID string, includeRevoked bool) (*core.Connection, []core.ConnectionGrant, error)
	GrantWorkflow(ctx context.Context, a connectiongrants.Access, connectionID string, g connectiongrants.Grant) (*core.ConnectionGrant, error)
	RevokeGrant(ctx context.Context, a connectiongrants.Access, connectionID, grantID string) (*core.ConnectionGrant, error)
	SetAttendedAgentAccess(ctx context.Context, a connectiongrants.Access, connectionID string, enabled bool) (*core.ConnectionGrant, error)
	RequestAccess(ctx context.Context, a connectiongrants.Access, connectionID string, p core.GrantPrincipal, runID string) (*core.ConnectionGrantRequest, error)
	ListRequests(ctx context.Context, a connectiongrants.Access, f connectiongrants.RequestFilter) ([]core.ConnectionGrantRequest, map[string]*core.Connection, error)
	Decide(ctx context.Context, a connectiongrants.Access, d connectiongrants.Decision) (*core.ConnectionGrantRequest, *core.ConnectionGrant, error)
	PreviewWorkflow(ctx context.Context, a connectiongrants.Access, connectionID string, p core.GrantPrincipal, requestID string) (*core.Connection, *connectiongrants.Preview, error)
	DisplayName(ctx context.Context, p core.GrantPrincipal) string
}

// Connections is the slice of *connections.Service the handlers serve.
// *connections.Service implements it.
type Connections interface {
	ListIntegrations() []connections.Integration
	OrgIntegrationPolicies(ctx context.Context, userID, orgID string, integrationIDs []string) (map[string]connections.IntegrationPolicy, error)
	List(ctx context.Context, userID, integrationID string) ([]*core.Connection, error)
	ListOrg(ctx context.Context, userID, orgID, integrationID string) ([]*core.Connection, error)
	Get(ctx context.Context, userID, id string) (*core.Connection, error)
	CreateAPIKey(ctx context.Context, p connections.CreateAPIKeyParams) (*core.Connection, error)
	CreateReliantToken(ctx context.Context, p connections.CreateReliantTokenParams) (*core.Connection, error)
	StartOAuth(ctx context.Context, p connections.StartParams) (string, error)
	CompleteOAuthFlow(ctx context.Context, p connections.CompleteParams) (*connections.Completion, error)
	Test(ctx context.Context, userID, id string) (*connections.TestResult, error)
	Rename(ctx context.Context, userID, id, name string) (*core.Connection, error)
	SetDefault(ctx context.Context, userID, id string) (*core.Connection, error)
	Delete(ctx context.Context, userID, id string) error
	QueryEvents(ctx context.Context, userID, orgID string, f core.ConnectionEventFilter) ([]core.ConnectionEvent, error)

	// An org's own connections (owner_org_id on the request).
	GetOrg(ctx context.Context, userID, orgID, id string) (*core.Connection, error)
	TestOrg(ctx context.Context, userID, orgID, id string) (*connections.TestResult, error)
	RenameOrg(ctx context.Context, userID, orgID, id, name string) (*core.Connection, error)
	SetDefaultOrg(ctx context.Context, userID, orgID, id string) (*core.Connection, error)
	DeleteOrg(ctx context.Context, userID, orgID, id string) error
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("connection: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("connection: Deps.Config is required")
	}
	if d.Connections == nil {
		return fmt.Errorf("connection: Deps.Connections is required")
	}
	if d.Chats == nil {
		return fmt.Errorf("connection: Deps.Chats is required")
	}
	return nil
}

// Service implements the connection Connect RPC service over
// connections.Service.
type Service struct {
	reliantv1connect.UnimplementedConnectionServiceHandler
	deps Deps
}

// New creates a new connection service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	return &Service{deps: deps}, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "connection"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := reliantv1connect.NewConnectionServiceHandler(s, opts...)
	mux.Handle(path, handler)
}

// RegisterHTTP registers plain HTTP handlers (callbacks, REST endpoints)
// outside Connect RPC. The stack provides recovery/logging/audit; auth is
// per-route. Override to add endpoints — forge.yaml webhooks are wired
// automatically (do not call RegisterWebhookRoutes here). See the forge
// `api` skill.
func (s *Service) RegisterHTTP(_ *http.ServeMux, _ func(http.Handler) http.Handler) {
	// No HTTP endpoints by default. Example:
	//   mux.Handle("POST /api/callbacks/oauth", stack(http.HandlerFunc(s.HandleOAuthCallback)))
}

// Ensure the generated protobuf package import remains referenced even before methods exist.
var _ = pb.File_reliant_v1_connection_proto
