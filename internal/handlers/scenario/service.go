package scenario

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

// Deps holds dependencies for the scenario service. The composition graph
// constructs it (internal/app/compose.go). The rpc methods on *Service are
// where this service's logic lives; see the forge `api` / `services` skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config

	// Repo reads the workflows the caller's scenarios run against.
	Repo Repository
	// Scenarios stores the caller's scenarios.
	Scenarios Scenarios
	// ProjectRows reads a project by id; the handler decides access on it.
	ProjectRows ProjectReader
	// Projects reads a project the caller may write (owner and org decided
	// together: projectaccess).
	Projects projectaccess.Service
	// Drafts reads the caller's saved workflows the scenarios belong to.
	Drafts Drafts
	// ProjectConfigs reads a project's synced scenarios.
	ProjectConfigs ProjectConfigs
	// Router writes an uploaded scenario file onto the caller's machine
	// (UploadScenario). The API server always has one; without it
	// UploadScenario answers Unavailable.
	// forge:optional-dep
	Router Sender
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("scenario: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("scenario: Deps.Config is required")
	}
	if d.Repo == nil {
		return fmt.Errorf("scenario: Deps.Repo is required")
	}
	if d.Scenarios == nil {
		return fmt.Errorf("scenario: Deps.Scenarios is required")
	}
	if d.ProjectConfigs == nil {
		return fmt.Errorf("scenario: Deps.ProjectConfigs is required")
	}
	if d.ProjectRows == nil {
		return fmt.Errorf("scenario: Deps.ProjectRows is required")
	}
	if d.Projects == nil {
		return fmt.Errorf("scenario: Deps.Projects is required")
	}
	if d.Drafts == nil {
		return fmt.Errorf("scenario: Deps.Drafts is required")
	}
	return nil
}

// Service implements the scenario Connect RPC service.
type Service struct {
	reliantv1connect.UnimplementedScenarioServiceHandler
	deps Deps
}

// New creates a new scenario service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	return &Service{deps: deps}, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "scenario"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := reliantv1connect.NewScenarioServiceHandler(s, opts...)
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
var _ = pb.File_reliant_v1_scenario_proto
