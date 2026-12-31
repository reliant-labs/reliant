package repo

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

// Deps holds dependencies for the repo service. The composition graph
// constructs it (internal/app/compose.go). The rpc methods on *Service are
// where this service's logic lives; see the forge `api` / `services` skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config

	// Repo reads and writes a project's nested repos and checks that the
	// caller owns the project.
	Repo Repository
	// Projects reads a project the caller may write (owner and org decided
	// together: projectaccess).
	Projects projectaccess.Service
	// Repos lists a project's nested repos (deps.go).
	Repos RepoLister
	// Router runs repo discovery and git inspection on the caller's
	// daemon, which owns the filesystem. The API server always has one; in
	// a composition without one, the rpcs that need the filesystem fail
	// and listing and removing still work.
	// forge:optional-dep
	Router Sender
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("repo: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("repo: Deps.Config is required")
	}
	if d.Repo == nil {
		return fmt.Errorf("repo: Deps.Repo is required")
	}
	if d.Repos == nil {
		return fmt.Errorf("repo: Deps.Repos is required")
	}
	if d.Projects == nil {
		return fmt.Errorf("repo: Deps.Projects is required")
	}
	return nil
}

// Service implements the repo Connect RPC service.
type Service struct {
	reliantv1connect.UnimplementedRepoServiceHandler
	deps Deps
}

// New creates a new repo service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	return &Service{deps: deps}, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "repo"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := reliantv1connect.NewRepoServiceHandler(s, opts...)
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
var _ = pb.File_reliant_v1_repo_proto
