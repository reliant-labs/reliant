package work

import (
	"fmt"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	reliantv1connect "github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/config"
)

// Deps holds dependencies for the work service. Composition
// (internal/app/compose.go) supplies Logger/Config and resolves added fields
// by type. The rpc methods on *Service are where this service's logic lives;
// see the forge `api` / `services` skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config
	// Domain is the tasks-and-goals domain (internal/work), which asks the
	// feature gate on every call.
	Domain Domain
	// Notifications carries the web app's origin (app_url), which the links
	// a client builds from GetWorkAccess start with. Without it app_url is
	// empty.
	// forge:optional-dep
	Notifications *configv1.NotificationsConfig
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("work: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("work: Deps.Config is required")
	}
	if d.Domain == nil {
		return fmt.Errorf("work: Deps.Domain is required")
	}
	return nil
}

// Service implements the work Connect RPC service.
type Service struct {
	reliantv1connect.UnimplementedWorkServiceHandler
	deps Deps
}

// New creates a new work service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	return &Service{deps: deps}, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "work"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := reliantv1connect.NewWorkServiceHandler(s, opts...)
	mux.Handle(path, handler)
}

// RegisterHTTP registers no plain HTTP routes.
func (s *Service) RegisterHTTP(_ *http.ServeMux, _ func(http.Handler) http.Handler) {}
