// Package engine_run serves reliant.engine.v1's EngineRunService: Reliant
// Engine's runs (dev-docs/design/reliant-engine.md §3.3). A customer's backend
// (its app principal, a service account's `rlat_` key) starts a workflow for
// one of its end users, reads and cancels its runs, and streams each run's
// events.
//
// It is a THIN projection, never a second run engine: every rpc delegates to
// reliant.v1's RunService (Deps.Runs, the shared seam) and the run event log
// (Deps.Events), and keeps only what is Engine's own in engine_runs (the end
// user and the metadata tags). Every rpc first asks whether the caller's org
// holds Reliant Engine (admit), and refuses with engine_not_enabled when it
// does not: Engine ships dark (D14).
package engine_run

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"buf.build/go/protovalidate"
	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/protobuf/proto"

	enginev1connect "github.com/reliant-labs/reliant/gen/reliant/engine/v1/enginev1connect"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/pkg/config"
)

// Deps holds dependencies for the engine_run service. The composition graph
// constructs it (internal/app/compose.go).
type Deps struct {
	Logger *slog.Logger
	Config *config.Config

	// Runs is reliant.v1's RunService: the shared seam every rpc delegates
	// to (deps.go).
	Runs Runs
	// Records is engine_runs (store.EngineRunExtStore).
	Records Records
	// Events reads a run's event log (runlog.Service).
	Events Events
	// EndUsers resolves StartRun's end_user to the end-user principal the
	// run's chat is attributed to (endusers.Service).
	EndUsers EndUsers
	// Gate answers whether an org holds Reliant Engine
	// (featuregate.NewEntitled over control-plane's org entitlements).
	Gate featuregate.Gate
	// Admission admits a new run's org before StartRun starts it
	// (internal/engineadmission): it refuses an org with no Engine rate or
	// a wallet that cannot cover a node execution. A deployment with no
	// control plane admits every run (nothing is metered).
	Admission Admission
	// Catalog resolves StartRun's workflow to the published version the run
	// is pinned to (workflowcatalog.Resolver). A builtin:// ref bypasses it.
	Catalog Catalog
	// AppProjects hosts a run that names no project in the app's hidden app
	// project, created on first use (store.ProjectExtStore).
	AppProjects AppProjects
	// Orgs names the org a request acts in. Nil is a deployment with no
	// orgs, where Engine is refused: it is granted to an org.
	// forge:optional-dep
	Orgs OrgResolver
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("engine_run: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("engine_run: Deps.Config is required")
	}
	if d.Runs == nil {
		return fmt.Errorf("engine_run: Deps.Runs is required")
	}
	if d.Records == nil {
		return fmt.Errorf("engine_run: Deps.Records is required")
	}
	if d.Events == nil {
		return fmt.Errorf("engine_run: Deps.Events is required")
	}
	if d.EndUsers == nil {
		return fmt.Errorf("engine_run: Deps.EndUsers is required")
	}
	if d.Gate == nil {
		return fmt.Errorf("engine_run: Deps.Gate is required")
	}
	if d.Admission == nil {
		return fmt.Errorf("engine_run: Deps.Admission is required")
	}
	if d.Catalog == nil {
		return fmt.Errorf("engine_run: Deps.Catalog is required")
	}
	if d.AppProjects == nil {
		return fmt.Errorf("engine_run: Deps.AppProjects is required")
	}
	return nil
}

// Service implements the EngineRunService Connect RPC service.
type Service struct {
	enginev1connect.UnimplementedEngineRunServiceHandler
	deps Deps
}

// New creates a new engine_run service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	return &Service{deps: deps}, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "engine_run"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := enginev1connect.NewEngineRunServiceHandler(s, opts...)
	mux.Handle(path, handler)
}

// RegisterHTTP mounts StreamRunEvents' REST projection, server-sent events
// at GET /engine/v1/runs/{run_id}/events (sse.go). It relays each request in
// process to the StreamRunEvents procedure on the same mux, so the request is
// authenticated, scope-checked and admitted by exactly the chain a Connect
// call is.
func (s *Service) RegisterHTTP(mux *http.ServeMux, stack func(http.Handler) http.Handler) {
	h := http.Handler(newEventsSSE(mux))
	if stack != nil {
		h = stack(h)
	}
	mux.Handle(EventsSSEPattern, h)
}

// admit is every rpc's first step: the caller, and the org it acts in, which
// must hold Reliant Engine. It fails closed: no org, an org without the
// grant, a deployment with no orgs, and an entitlement that cannot be read
// are all refused. Returns the caller's user id and org.
func (s *Service) admit(ctx context.Context) (userID, orgID string, err error) {
	userID = auth.MustGetUserID(ctx)
	if s.deps.Orgs == nil {
		return "", "", notEnabled()
	}
	orgID, err = s.deps.Orgs.ActingOrg(ctx, userID, "")
	if err != nil {
		return "", "", err
	}
	if orgID == "" {
		return "", "", notEnabled()
	}
	ok, err := s.deps.Gate.Allowed(ctx, featuregate.Engine, userID, orgID)
	if err != nil {
		return "", "", svcerr.WithCause(svcerr.Unavailable("could not verify Reliant Engine access; try again"), err)
	}
	if !ok {
		return "", "", notEnabled()
	}
	return userID, orgID, nil
}

// notEnabled is the refusal of an org without Reliant Engine.
func notEnabled() error {
	return svcerr.WithReason(svcerr.PermissionDenied(
		"Reliant Engine is not enabled for this organization; it is available by request"),
		errreason.EngineNotEnabled)
}

// validate enforces msg's buf.validate rules, the bounds its proto declares
// (no interceptor enforces them on this server).
func validate(msg proto.Message) error {
	if err := protovalidate.Validate(msg); err != nil {
		return svcerr.InvalidArgument(err.Error())
	}
	return nil
}
