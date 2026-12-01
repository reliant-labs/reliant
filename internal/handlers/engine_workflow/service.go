package engine_workflow

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"buf.build/go/protovalidate"
	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/protobuf/proto"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	enginev1connect "github.com/reliant-labs/reliant/gen/reliant/engine/v1/enginev1connect"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/workflowcatalog"
	"github.com/reliant-labs/reliant/pkg/config"
)

// Deps holds dependencies for the engine_workflow service. Composition
// (internal/app/compose.go) supplies Logger/Config and resolves added fields
// by type. The rpc methods on *Service are where this service's logic lives;
// see the forge `api` / `services` skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config
	// Catalog is the published workflow catalog every rpc delegates to.
	Catalog workflowcatalog.Service
	// Gate answers whether an org holds Reliant Engine (the same gate
	// engine_run asks). nil refuses every rpc.
	// forge:optional-dep
	Gate featuregate.Gate
	// Orgs names the org a request acts in (orgs.Resolver.ActingOrg). nil
	// refuses every rpc.
	// forge:optional-dep
	Orgs OrgResolver
}

// OrgResolver names the org a request acts in: a machine credential's own
// org, else the caller's default (orgs.Resolver.ActingOrg).
type OrgResolver interface {
	ActingOrg(ctx context.Context, userID, requested string) (string, error)
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("engine_workflow: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("engine_workflow: Deps.Config is required")
	}
	if d.Catalog == nil {
		return fmt.Errorf("engine_workflow: Deps.Catalog is required")
	}
	return nil
}

// Service implements the engine_workflow Connect RPC service.
type Service struct {
	enginev1connect.UnimplementedEngineWorkflowServiceHandler
	deps Deps
}

// New creates a new engine_workflow service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	return &Service{deps: deps}, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "engine_workflow"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := enginev1connect.NewEngineWorkflowServiceHandler(s, opts...)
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

// admit is every rpc's first step: the caller, and the org it acts in, which
// must hold Reliant Engine. An org without it is refused with
// engine_not_enabled, as by every reliant.engine.v1 rpc. msg's buf.validate
// rules are enforced here (no interceptor enforces them on this server).
func (s *Service) admit(ctx context.Context, msg proto.Message) (userID, orgID string, err error) {
	userID = auth.MustGetUserID(ctx)
	if err := protovalidate.Validate(msg); err != nil {
		return "", "", svcerr.InvalidArgument(err.Error())
	}
	if s.deps.Orgs == nil || s.deps.Gate == nil {
		return "", "", notEnabled()
	}
	orgID, err = s.deps.Orgs.ActingOrg(ctx, userID, "")
	if err != nil {
		return "", "", err
	}
	if orgID == "" {
		return "", "", notEnabled()
	}
	ok, err := s.deps.Gate.Allowed(ctx, featuregate.Engine, userID, orgID)
	if err != nil {
		return "", "", svcerr.WithCause(svcerr.Unavailable("could not verify Reliant Engine access; try again"), err)
	}
	if !ok {
		return "", "", notEnabled()
	}
	return userID, orgID, nil
}

// notEnabled is the refusal of an org without Reliant Engine.
func notEnabled() error {
	return svcerr.WithReason(svcerr.PermissionDenied(
		"Reliant Engine is not enabled for this organization; it is available by request"),
		errreason.EngineNotEnabled)
}

// Ensure the generated protobuf package import remains referenced even before methods exist.
var _ = pb.File_reliant_engine_v1_workflow_proto
