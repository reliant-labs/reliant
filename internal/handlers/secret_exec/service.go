package secret_exec

import (
	"fmt"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	reliantv1connect "github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/secretexec"
)

// Deps holds dependencies for the secret_exec service. The composition graph
// constructs it (internal/app/compose.go). The rpc methods on *Service are
// where this service's logic lives; see the forge `api` / `services` skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config

	// Repo writes a card's chat feed update and unread mark, in the
	// transaction ApprovalWrites records the card in.
	Repo Repository
	// ApprovalWrites records the card (approvalwrite.Service).
	ApprovalWrites ApprovalWriter
	// Approvals reads the cards this service raised (store.ApprovalExtStore).
	Approvals Approvals
	// Chats reads the chat a card is raised in (store.ChatExtStore).
	Chats Chats
	// Threads checks that a card's thread is its chat's (store.ThreadExtStore).
	Threads Threads
	// Daemons reads the caller's machine (store.DaemonExtStore).
	Daemons Daemons
	// Closer closes a card nobody will act on (approvalclose.Closer).
	Closer Closer
	// Tickets reports whether an approved card was already used
	// (store.SecretExecTicketExtStore).
	Tickets Tickets
	// Catalogs finds the secrets the caller may use, as the caller.
	// Optional: without it (self-hosted, no control plane) every request is
	// refused.
	//
	// forge:optional-dep
	Catalogs Catalogs
	// Resolver mints an approved card's ticket and resolves its secrets
	// through the control plane's private controller. Optional: without it
	// (no RELIANT_API_HOSTED_ACTIONS_URL) every request is refused.
	//
	// forge:optional-dep
	Resolver secretexec.Resolver
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("secret_exec: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("secret_exec: Deps.Config is required")
	}
	if d.Repo == nil {
		return fmt.Errorf("secret_exec: Deps.Repo is required")
	}
	if d.ApprovalWrites == nil {
		return fmt.Errorf("secret_exec: Deps.ApprovalWrites is required")
	}
	if d.Approvals == nil {
		return fmt.Errorf("secret_exec: Deps.Approvals is required")
	}
	if d.Chats == nil {
		return fmt.Errorf("secret_exec: Deps.Chats is required")
	}
	if d.Threads == nil {
		return fmt.Errorf("secret_exec: Deps.Threads is required")
	}
	if d.Daemons == nil {
		return fmt.Errorf("secret_exec: Deps.Daemons is required")
	}
	if d.Closer == nil {
		return fmt.Errorf("secret_exec: Deps.Closer is required")
	}
	if d.Tickets == nil {
		return fmt.Errorf("secret_exec: Deps.Tickets is required")
	}
	return nil
}

// Service implements the secret_exec Connect RPC service.
type Service struct {
	reliantv1connect.UnimplementedSecretExecServiceHandler
	deps Deps
}

// New creates a new secret_exec service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	return &Service{deps: deps}, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "secret_exec"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := reliantv1connect.NewSecretExecServiceHandler(s, opts...)
	mux.Handle(path, handler)
}

// RegisterHTTP registers plain HTTP handlers outside Connect RPC. This
// service has none.
func (s *Service) RegisterHTTP(_ *http.ServeMux, _ func(http.Handler) http.Handler) {}

// Ensure the generated protobuf package import remains referenced even before methods exist.
var _ = pb.File_reliant_v1_secret_exec_proto
