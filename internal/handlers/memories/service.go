// Package memories serves reliant.v1.MemoryService: what Reliant remembers,
// for the person it remembers it for (MEMORY_DESIGN.md §6.1). Every rpc is a
// thin translation onto internal/memory, whose ScopeFor is the one place
// that decides what a caller may read or change; nothing here reads memory
// rows itself.
package memories

import (
	"fmt"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	reliantv1connect "github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/config"
)

// Deps holds dependencies for the memories service. Composition
// (internal/app/compose.go) supplies Logger/Config and resolves added fields
// by type. The rpc methods on *Service are where this service's logic lives;
// see the forge `api` / `services` skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config
	// Memory is the memory store: every read and write goes through it, and
	// through its ScopeFor.
	Memory Memory
	// Chats reads the chat a write names, to check the caller may act in it
	// (store.ChatExtStore).
	Chats ChatRows
	// Threads checks that a named thread is the named chat's
	// (store.ThreadExtStore).
	Threads Threads
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("memories: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("memories: Deps.Config is required")
	}
	if d.Memory == nil {
		return fmt.Errorf("memories: Deps.Memory is required")
	}
	if d.Chats == nil {
		return fmt.Errorf("memories: Deps.Chats is required")
	}
	if d.Threads == nil {
		return fmt.Errorf("memories: Deps.Threads is required")
	}
	return nil
}

// Service implements the memories Connect RPC service.
type Service struct {
	reliantv1connect.UnimplementedMemoryServiceHandler
	deps Deps
}

// New creates a new memories service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	return &Service{deps: deps}, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "memories"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := reliantv1connect.NewMemoryServiceHandler(s, opts...)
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
var _ = pb.File_reliant_v1_memory_proto
