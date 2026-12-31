package forge

import (
	"fmt"
	"log/slog"
	"net/http"

	"github.com/reliant-labs/reliant/internal/projectaccess"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	reliantv1connect "github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/config"
)

// Deps holds dependencies for the forge service. The composition graph
// constructs it (internal/app/compose.go); every rpc reaches a daemon through
// the router, because a forge project's state is on the user's machine, never
// on this server, and RELIANT_DISABLE_FORGE_API turns the whole service off
// (apiMountOptions). The rpc methods on *Service are where this service's
// logic lives; see the forge `api` / `services` skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config

	// Router carries each forge.* command to the caller's daemon.
	Router Router
	// Repo resolves a project to its path on the daemon, enforcing that the
	// caller owns it, and records forge's name for the project.
	Repo Repository
	// Projects reads a project the caller may write (owner and org decided
	// together: projectaccess).
	Projects projectaccess.Service
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("forge: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("forge: Deps.Config is required")
	}
	if d.Router == nil {
		return fmt.Errorf("forge: Deps.Router is required")
	}
	if d.Repo == nil {
		return fmt.Errorf("forge: Deps.Repo is required")
	}
	if d.Projects == nil {
		return fmt.Errorf("forge: Deps.Projects is required")
	}
	return nil
}

// Service implements the forge Connect RPC service.
type Service struct {
	reliantv1connect.UnimplementedForgeServiceHandler
	deps Deps
}

// New creates a new forge service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	return &Service{deps: deps}, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "forge"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := reliantv1connect.NewForgeServiceHandler(s, opts...)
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
var _ = pb.File_reliant_v1_forge_proto
