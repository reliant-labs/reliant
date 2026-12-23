package project_group

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/orm"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	reliantv1connect "github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectgroups"
	"github.com/reliant-labs/reliant/pkg/config"
)

// Groups stores project groups. store.ProjectGroupExtStore satisfies it.
type Groups interface {
	InsertProjectGroup(ctx context.Context, g *core.ProjectGroup) error
	GetProjectGroup(ctx context.Context, id string) (*core.ProjectGroup, error)
	// LockProjectGroup reads the group under its row lock, inside the
	// transaction an edit runs in (Deps.Tx).
	LockProjectGroup(ctx context.Context, id string) (*core.ProjectGroup, error)
	ListProjectGroupsVisibleTo(ctx context.Context, orgID, userID string) ([]*core.ProjectGroup, error)
	ReplaceProjectGroup(ctx context.Context, g *core.ProjectGroup) error
	RemoveProjectGroup(ctx context.Context, id string) error
}

// Members resolves a group's members for a caller, and decides which of a
// list of projects a caller may read. projectgroups.Resolver satisfies it.
type Members interface {
	ResolveGroups(ctx context.Context, userID string, groups []*core.ProjectGroup) (map[string]projectgroups.Resolved, error)
	Readable(ctx context.Context, userID string, ids []string) (map[string]projectgroups.Member, error)
}

// Shares writes a project's visibility with its share event: the writer
// SharingService.SetProjectVisibility uses. store.ShareEventExtStore
// satisfies it. It runs in the edit's transaction (Deps.Tx), so a group's
// change and the shares it makes land together.
type Shares interface {
	ApplyShareChange(ctx context.Context, c core.ShareChange) (bool, error)
}

// OrgResolver names the org a request acts in. *orgs.Resolver is one.
type OrgResolver interface {
	// Named is the org the request names, once the caller is verified a
	// live member of it; "" when it names none.
	Named(ctx context.Context, userID, requested string) (string, error)
	// DefaultOrg is the caller's default org; "" when they have none or the
	// deployment has no orgs.
	DefaultOrg(ctx context.Context, userID string) (string, error)
}

// TxRunner runs fn in one transaction. *orm.Client is one.
type TxRunner interface {
	RunTx(ctx context.Context, policy orm.TxPolicy, fn func(ctx context.Context) error) error
}

// Deps holds dependencies for the project_group service. Composition
// (internal/app/compose.go) supplies Logger/Config and resolves added fields
// by type. The rpc methods on *Service are where this service's logic lives;
// see the forge `api` / `services` skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config
	// Groups stores the groups.
	Groups Groups
	// Members resolves a group's members for the caller.
	Members Members
	// Shares shares a group's projects with its org (share.go).
	Shares Shares
	// Tx opens the transaction an edit reads, decides and writes in.
	Tx TxRunner
	// Orgs names the org a list or a create acts in. Without one (a
	// deployment with no orgs) every group has no org and is private.
	//
	// forge:optional-dep
	Orgs OrgResolver
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("project_group: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("project_group: Deps.Config is required")
	}
	if d.Groups == nil {
		return fmt.Errorf("project_group: Deps.Groups is required")
	}
	if d.Members == nil {
		return fmt.Errorf("project_group: Deps.Members is required")
	}
	if d.Shares == nil {
		return fmt.Errorf("project_group: Deps.Shares is required")
	}
	if d.Tx == nil {
		return fmt.Errorf("project_group: Deps.Tx is required")
	}
	return nil
}

// Service implements the project_group Connect RPC service.
type Service struct {
	reliantv1connect.UnimplementedProjectGroupServiceHandler
	deps Deps
}

// New creates a new project_group service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	return &Service{deps: deps}, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "project_group"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := reliantv1connect.NewProjectGroupServiceHandler(s, opts...)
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
var _ = pb.File_reliant_v1_project_group_proto
