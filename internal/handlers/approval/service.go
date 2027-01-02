package approval

import (
	"fmt"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	reliantv1connect "github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/config"
)

// Deps holds dependencies for the approval service. The composition graph
// (internal/app/compose.go) and the e2e story harness construct it. The rpc
// methods on *Service are where this service's logic lives; see the forge
// `api` / `services` skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config

	// Repo reads and resolves approvals, checks the chats that own them,
	// and writes the denial message a denied step leaves in the chat.
	Repo Repository
	// Approvals reads approvals (store.ApprovalExtStore).
	Approvals Approvals
	// ApprovalWrites resolves approvals (approvalwrite.Service).
	ApprovalWrites ApprovalWriter
	// Chats reads the chat an approval belongs to (store.ChatExtStore).
	Chats Chats
	// Signals delivers a resolved approval to the workflow parked on it.
	Signals Signaler
	// Deliveries keeps which saved decisions are still to be sent
	// (store.ApprovalDecisionDeliveryExtStore).
	Deliveries DecisionDeliveries
	// Connections checks the connection a person made to approve an agent's
	// connection proposal (propose_connection). Optional: without it such a
	// proposal cannot be approved, only denied.
	Connections ProposalConnections
	// Grants writes the pipeline capability grants an approved
	// capability-grant card asks for (internal/pipeline/grants). Optional:
	// without it such a card cannot be approved, only denied.
	//
	// forge:optional-dep
	Grants CapabilityGrants
	// Deciders reads who may decide a run's approvals: the `approval.decider`
	// its root recorded (store.WorkflowExtStore). Optional: without it no run
	// lets an org member decide, and no Engine end user decides anything
	// (who may cannot be read, so it fails closed).
	//
	// forge:optional-dep
	Deciders RunDeciders
	// ConnectionGrants decides a connection-grant card (an access request
	// for a host-pinned connection). Optional: without it such a card can be
	// decided only from Settings → Integrations → the connection → Requests.
	//
	// forge:optional-dep
	ConnectionGrants ConnectionGrantDecider
	// SecretRequests closes a secret-request card (a control-plane
	// credential request) to the state control-plane holds it in: a person
	// decided it there, as themselves. Without it such a card is refused.
	//
	// forge:optional-dep
	SecretRequests SecretRequestReconciler
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("approval: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("approval: Deps.Config is required")
	}
	if d.Repo == nil {
		return fmt.Errorf("approval: Deps.Repo is required")
	}
	if d.Approvals == nil {
		return fmt.Errorf("approval: Deps.Approvals is required")
	}
	if d.ApprovalWrites == nil {
		return fmt.Errorf("approval: Deps.ApprovalWrites is required")
	}
	if d.Chats == nil {
		return fmt.Errorf("approval: Deps.Chats is required")
	}
	if d.Signals == nil {
		return fmt.Errorf("approval: Deps.Signals is required")
	}
	if d.Deliveries == nil {
		return fmt.Errorf("approval: Deps.Deliveries is required")
	}
	return nil
}

// Service implements the approval Connect RPC service.
type Service struct {
	reliantv1connect.UnimplementedApprovalServiceHandler
	deps Deps
}

// New creates a new approval service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	return &Service{deps: deps}, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "approval"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := reliantv1connect.NewApprovalServiceHandler(s, opts...)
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
var _ = pb.File_reliant_v1_approval_proto
