package engine_end_user

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	enginev1connect "github.com/reliant-labs/reliant/gen/reliant/engine/v1/enginev1connect"
	"github.com/reliant-labs/reliant/internal/endusers"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
	"github.com/reliant-labs/reliant/pkg/config"
)

// Tokens mints and revokes end-user session tokens: the deployment's token
// authority (tokenauthority.Authority satisfies it).
type Tokens interface {
	ExchangeEndUserSessionToken(ctx context.Context, req tokenauthority.EndUserSessionRequest) (tokenauthority.EndUserSession, error)
	RevokeEndUserTokens(ctx context.Context, orgID, endUserID string) (int64, error)
}

// Lifecycle holds database-backed end-user protection through token exchange
// or revocation and deletion. Implementations must not retry fn.
type Lifecycle interface {
	WithEngineEndUserLifecycle(ctx context.Context, orgID, id string, fn func(context.Context) error) error
}

// EngineGate decides whether an org may use Reliant Engine at all (the
// per-org `engine` entitlement, dev-docs/design/reliant-engine.md D14):
// nil when it may, else the refusal to answer with. It is stream 1's
// (reliant.engine.v1 EngineRunService), which owns the entitlement; until it
// is wired every org with an app key may manage its end users.
type EngineGate interface {
	RequireEngine(ctx context.Context, orgID string) error
}

// Deps holds dependencies for the engine_end_user service. Composition
// (internal/app/compose.go) supplies Logger/Config and resolves added fields
// by type. The rpc methods on *Service are where this service's logic lives;
// see the forge `api` / `services` skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config
	// EndUsers stores the org's end users.
	EndUsers endusers.Service
	// Tokens mints and revokes their session tokens.
	Tokens Tokens
	// Lifecycle serializes mint and delete across replicas.
	Lifecycle Lifecycle
	// Shredder destroys a deleted end user's sealed data: slice 2's vault
	// TenantEndUser (internal/vault/vault.go; engine design §4.2).
	// endusers.NoShred today: slice 1 seals nothing per end user.
	Shredder endusers.Shredder
	// Gate refuses an org without Reliant Engine. nil admits every org
	// (EngineGate).
	//
	// forge:optional-dep
	Gate EngineGate
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("engine_end_user: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("engine_end_user: Deps.Config is required")
	}
	if d.EndUsers == nil {
		return fmt.Errorf("engine_end_user: Deps.EndUsers is required")
	}
	if d.Tokens == nil {
		return fmt.Errorf("engine_end_user: Deps.Tokens is required")
	}
	if d.Lifecycle == nil {
		return fmt.Errorf("engine_end_user: Deps.Lifecycle is required")
	}
	if d.Shredder == nil {
		return fmt.Errorf("engine_end_user: Deps.Shredder is required")
	}
	return nil
}

// Service implements the engine_end_user Connect RPC service.
type Service struct {
	enginev1connect.UnimplementedEngineEndUserServiceHandler
	deps Deps
}

// New creates a new engine_end_user service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	return &Service{deps: deps}, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "engine_end_user"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := enginev1connect.NewEngineEndUserServiceHandler(s, opts...)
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
var _ = pb.File_reliant_engine_v1_end_user_proto
