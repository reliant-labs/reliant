package gtm

import (
	"fmt"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	reliantv1connect "github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/config"
)

// Deps holds dependencies for the gtm service. Composition
// (internal/app/compose.go) supplies Logger/Config and resolves added fields
// by type. The rpc methods on *Service are where this service's logic lives;
// see the forge `api` / `services` skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config

	// Service is the GTM domain (internal/gtm): the gate, org scoping,
	// validation and who may do what are all its. nil (until internal/app's
	// GTM provider wires it) is GTM absent: every rpc answers the bare
	// NotFound a refusal gets, and GetGtmAccess answers enabled = false.
	// forge:optional-dep
	Service ServiceService

	// SharePage serves the public share-link page (GET /s/{token}) on the
	// share origin; nil, or one with no share origin, mounts nothing.
	// forge:optional-dep
	SharePage SharePageRoutes

	// OrgFeatures is each org's own switch for GTM (internal/orgfeatures),
	// which GetGtmOrgEnablement reads and SetGtmOrgEnabled writes. nil:
	// both answer Unavailable.
	// forge:optional-dep
	OrgFeatures OrgFeatures

	// Gtm is ServerProcessConfig.gtm: whether the switch is offered
	// (all_orgs) and which orgs have GTM whatever it says
	// (allowed_org_ids). nil is neither.
	// forge:optional-dep
	Gtm *configv1.GtmConfig
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("gtm: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("gtm: Deps.Config is required")
	}
	return nil
}

// Service implements the gtm Connect RPC service.
type Service struct {
	reliantv1connect.UnimplementedGtmServiceHandler
	deps Deps
}

// New creates a new gtm service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	return &Service{deps: deps}, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "gtm"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := reliantv1connect.NewGtmServiceHandler(s, opts...)
	mux.Handle(path, handler)
}

// RegisterHTTP registers plain HTTP handlers (callbacks, REST endpoints)
// outside Connect RPC. The stack provides recovery/logging/audit; auth is
// per-route. Override to add endpoints — forge.yaml webhooks are wired
// automatically (do not call RegisterWebhookRoutes here). See the forge
// `api` skill.
func (s *Service) RegisterHTTP(mux *http.ServeMux, stack func(http.Handler) http.Handler) {
	// The share-link page: public by design (the token is the credential),
	// answering only on the share origin (internal/gtm/sharepage).
	if s.deps.SharePage != nil {
		s.deps.SharePage.Register(mux, stack)
	}
}

// Ensure the generated protobuf package import remains referenced even before methods exist.
var _ = pb.File_reliant_v1_gtm_proto
