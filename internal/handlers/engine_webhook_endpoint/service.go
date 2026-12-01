package engine_webhook_endpoint

import (
	"fmt"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	enginev1connect "github.com/reliant-labs/reliant/gen/reliant/engine/v1/enginev1connect"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/webhookout"
	"github.com/reliant-labs/reliant/pkg/config"
)

// Deps holds dependencies for the engine_webhook_endpoint service. Composition
// (internal/app/compose.go) supplies Logger/Config and resolves added fields
// by type. The rpc methods on *Service are where this service's logic lives;
// see the forge `api` / `services` skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config
	// Webhooks is the management of the org's endpoints, their secrets and
	// their delivery log (internal/webhookout): it decides who may act.
	Webhooks webhookout.Service
	// Orgs resolves the org a request acts in: a key's own org (a different
	// org_id is refused), else the named org, else the caller's default.
	// *orgs.Resolver is one; nil (a deployment with no orgs) refuses every
	// rpc, since Engine is granted to an org.
	// forge:optional-dep
	Orgs ActingOrgs
	// Gate answers whether an org holds Reliant Engine
	// (featuregate.Engine); every rpc is refused for one that does not.
	Gate featuregate.Gate
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("engine_webhook_endpoint: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("engine_webhook_endpoint: Deps.Config is required")
	}
	if d.Webhooks == nil {
		return fmt.Errorf("engine_webhook_endpoint: Deps.Webhooks is required")
	}
	if d.Gate == nil {
		return fmt.Errorf("engine_webhook_endpoint: Deps.Gate is required")
	}
	return nil
}

// Service implements the engine_webhook_endpoint Connect RPC service.
type Service struct {
	enginev1connect.UnimplementedEngineWebhookEndpointServiceHandler
	deps Deps
}

// New creates a new engine_webhook_endpoint service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	return &Service{deps: deps}, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "engine_webhook_endpoint"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := enginev1connect.NewEngineWebhookEndpointServiceHandler(s, opts...)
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
var _ = pb.File_reliant_engine_v1_webhook_proto
