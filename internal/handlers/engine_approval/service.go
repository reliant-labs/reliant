// Package engine_approval serves reliant.engine.v1's EngineApprovalService:
// Reliant Engine's human in the loop (dev-docs/design/reliant-engine.md
// §4.4, D4). An app lists what its runs wait on; its end users, holding
// end-user session tokens, approve, deny and answer inside the app's own
// product.
//
// It is a THIN projection, never a second decision path: Decide and Answer
// delegate to reliant.v1's ApprovalService and QuestionService
// (Deps.Approvals, Deps.Questions, the shared seams), which admit only an
// end-user session token (auth.RequireEndUserDecider) and only for that end
// user's runs (authz, END USERS), and resolve exactly as an in-app decision
// does. Every rpc first asks whether the caller's org holds Reliant Engine
// (admit): Engine ships dark (D14).
package engine_approval

import (
	"fmt"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"

	enginev1connect "github.com/reliant-labs/reliant/gen/reliant/engine/v1/enginev1connect"
	"github.com/reliant-labs/reliant/internal/config"
)

// Deps holds dependencies for the engine_approval service. Composition
// (internal/app/compose.go) supplies Logger/Config and resolves added fields
// by type. The rpc methods on *Service are where this service's logic lives;
// see the forge `api` / `services` skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config
	// Approvals is reliant.v1's ApprovalService: the seam Decide delegates
	// to (deps.go).
	Approvals Approvals
	// Questions is reliant.v1's QuestionService: the seam Answer delegates
	// to (deps.go).
	Questions Questions
	// Pending lists what Engine runs wait on (store.EngineRunExtStore).
	Pending Pending
	// Gate refuses an org without Reliant Engine (*app.EngineGate).
	Gate EngineGate
	// Orgs names the org a request acts in. Nil is a deployment with no
	// orgs, where Engine is refused: it is granted to an org.
	// forge:optional-dep
	Orgs OrgResolver
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("engine_approval: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("engine_approval: Deps.Config is required")
	}
	if d.Approvals == nil {
		return fmt.Errorf("engine_approval: Deps.Approvals is required")
	}
	if d.Questions == nil {
		return fmt.Errorf("engine_approval: Deps.Questions is required")
	}
	if d.Pending == nil {
		return fmt.Errorf("engine_approval: Deps.Pending is required")
	}
	if d.Gate == nil {
		return fmt.Errorf("engine_approval: Deps.Gate is required")
	}
	return nil
}

// Service implements the engine_approval Connect RPC service.
type Service struct {
	enginev1connect.UnimplementedEngineApprovalServiceHandler
	deps Deps
}

// New creates a new engine_approval service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	return &Service{deps: deps}, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "engine_approval"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := enginev1connect.NewEngineApprovalServiceHandler(s, opts...)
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
