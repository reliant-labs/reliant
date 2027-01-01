// Package change_attribution serves reliant.v1.ChangeAttributionService: which
// pull requests were made with Reliant, the "Made by" column of a release's
// Changes tab. The proto holds the access table; rpc_list_change_contributions.go
// applies it, and access.go checks the caller's own access to the repository.
package change_attribution

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	reliantv1connect "github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// Changes reads which chats made a pull request and what that cost;
// store.ChangeAttributionExtStore satisfies it. It is all this service knows
// of where contributions are kept.
type Changes interface {
	// ListChangeLinks returns the chats linked to the queried pull requests,
	// with no access check.
	ListChangeLinks(ctx context.Context, q core.ChangeLinkQuery) ([]core.ChangeLink, error)
	// SumChangeUsage sums the model calls of each scope, with orgID's own
	// spend apart.
	SumChangeUsage(ctx context.Context, orgID string, scopes []core.ChangeScope) ([]core.ChangeUsage, error)
}

// Grants reads the access snapshots kept for trigger owners;
// store.PipelineStatusExtStore satisfies it.
type Grants interface {
	FreshIntegrationAccessByLabel(ctx context.Context, userID, integrationID, label string, freshAfter time.Time) ([]core.IntegrationAccessGrant, error)
}

// GitHub lists what a person's own GitHub account can access now, and records
// nothing; *ghaccess.Refresher satisfies it.
type GitHub interface {
	ReadAccess(ctx context.Context, userID string) ([]core.IntegrationAccessGrant, error)
}

// Deps holds dependencies for the change_attribution service. Composition
// (internal/app/compose.go) supplies Logger/Config and resolves added fields
// by type.
type Deps struct {
	Logger  *slog.Logger
	Config  *config.Config
	Changes Changes
	Grants  Grants
	// GitHub is nil when this deployment cannot read GitHub as the caller:
	// only a stored grant then proves access to a repository.
	//
	// forge:optional-dep
	GitHub GitHub
	// Now is the clock access freshness is judged by; nil is time.Now.
	//
	// forge:optional-dep
	Now func() time.Time
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("change_attribution: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("change_attribution: Deps.Config is required")
	}
	if d.Changes == nil {
		return fmt.Errorf("change_attribution: Deps.Changes is required")
	}
	if d.Grants == nil {
		return fmt.Errorf("change_attribution: Deps.Grants is required")
	}
	return nil
}

// Service implements the change_attribution Connect RPC service.
type Service struct {
	reliantv1connect.UnimplementedChangeAttributionServiceHandler
	deps Deps
	live *liveAccess
}

// New creates a new change_attribution service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	s := &Service{deps: deps}
	s.live = newLiveAccess(deps.GitHub, s.now)
	return s, nil
}

// now is the service's clock: Deps.Now, else the wall clock.
func (s *Service) now() time.Time {
	if s.deps.Now != nil {
		return s.deps.Now()
	}
	return time.Now()
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "change_attribution"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := reliantv1connect.NewChangeAttributionServiceHandler(s, opts...)
	mux.Handle(path, handler)
}

// RegisterHTTP registers plain HTTP handlers outside Connect RPC: none.
func (s *Service) RegisterHTTP(_ *http.ServeMux, _ func(http.Handler) http.Handler) {}

// Ensure the generated protobuf package import remains referenced even before methods exist.
var _ = pb.File_reliant_v1_change_attribution_proto
