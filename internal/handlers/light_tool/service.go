// Package light_tool serves reliant.v1.LightToolService: the quick reads a live
// voice call answers from, run without a model turn.
//
// catalog.go is the allow-list: every tool's name, words, arguments, class and
// runner, for the ones the server runs and the ones a client serves with
// existing RPCs. A server tool is a thin adapter (apps.go, forge.go) from a few
// speakable arguments onto the tool agents already have: an integration's or
// websearch through the tool executor (internal/toolexec), Reliant Cloud's
// through its hosted MCP connector (internal/mcpserver). Nothing here holds a
// credential or decides access; it adds the list, the classes and the bounds
// (render.go).
package light_tool

import (
	"fmt"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"

	reliantv1connect "github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/config"
)

// Deps holds dependencies for the light_tool service. Composition
// (internal/app/compose.go) supplies Logger/Config and resolves added fields
// by type. The rpc methods on *Service are where this service's logic lives;
// see the forge `api` / `services` skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config
	// Chats is where the caller's own chat is read.
	Chats ChatRows
	// Rows is where the chat's project is read.
	Rows Rows
	// AmbientMemory says whether the chat's agent works without memory.
	AmbientMemory AmbientMemory
	// Projects is where the project of a chat yet to be started is read, and
	// Orgs which organization that chat would be in.
	Projects Projects
	Orgs     Orgs
	// ChatAudience says whether anyone but its owner can see the chat.
	ChatAudience ChatAudience
	// RuleFiles and Memory are what a call is told of the person.
	RuleFiles RuleFiles
	Memory    Memory
	// Executor runs the integration tools and web search.
	Executor Executor
	// Connections says which apps are connected.
	Connections Connections
	// Forge reads Reliant Cloud; nil without a control plane, and then its
	// tools are not offered.
	//
	// forge:optional-dep
	Forge Forge
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("light_tool: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("light_tool: Deps.Config is required")
	}
	if d.Chats == nil {
		return fmt.Errorf("light_tool: Deps.Chats is required")
	}
	if d.Rows == nil {
		return fmt.Errorf("light_tool: Deps.Rows is required")
	}
	if d.AmbientMemory == nil {
		return fmt.Errorf("light_tool: Deps.AmbientMemory is required")
	}
	if d.Projects == nil {
		return fmt.Errorf("light_tool: Deps.Projects is required")
	}
	if d.Orgs == nil {
		return fmt.Errorf("light_tool: Deps.Orgs is required")
	}
	if d.ChatAudience == nil {
		return fmt.Errorf("light_tool: Deps.ChatAudience is required")
	}
	if d.RuleFiles == nil {
		return fmt.Errorf("light_tool: Deps.RuleFiles is required")
	}
	if d.Memory == nil {
		return fmt.Errorf("light_tool: Deps.Memory is required")
	}
	if d.Executor == nil {
		return fmt.Errorf("light_tool: Deps.Executor is required")
	}
	if d.Connections == nil {
		return fmt.Errorf("light_tool: Deps.Connections is required")
	}
	return nil
}

// Service implements the light_tool Connect RPC service.
type Service struct {
	reliantv1connect.UnimplementedLightToolServiceHandler
	deps Deps
}

// New creates a new light_tool service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	return &Service{deps: deps}, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "light_tool"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := reliantv1connect.NewLightToolServiceHandler(s, opts...)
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
