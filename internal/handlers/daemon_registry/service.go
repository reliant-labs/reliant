package daemon_registry

import (
	"fmt"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	reliantv1connect "github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/config"
)

// Deps holds dependencies for the daemon_registry service. The composition
// graph constructs it (internal/app/compose.go). The rpc methods on *Service
// are where this service's logic lives; see the forge `api` / `services`
// skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config

	// Repo reads the caller's daemons, their attachment leases and the
	// telemetry the gateway keeps on the daemon row.
	Repo Repository
	// Pools reads and writes machine labels and pools.
	Pools Pools
	// Queues reads the runs waiting for each pool, which ListMachinePools
	// shows in queue order. Nil shows no queue.
	// forge:optional-dep
	Queues PoolQueues
	// Samples and Alerts are the machines' history and alerts
	// (GetMachineHistory, Unavailable without them).
	// forge:optional-dep
	Samples MachineSamples
	// forge:optional-dep
	Alerts MachineAlerts
	// Drives is the wear and health of the machines' drives
	// (GetMachineDrives, SetMachineDriveSudo; Unavailable without it).
	// forge:optional-dep
	Drives MachineDrives
	// Mirror writes a renamed machine's name onto its registry row.
	Mirror Mirror
	// Router reaches the caller's attached daemons. ListDaemons nudges it
	// to register a local daemon before reading; ClearMachineCaches and the
	// local-model rpcs relay through it. Without it (cloud mode, where the
	// daemon is external) the relays report Unavailable.
	// forge:optional-dep
	Router Router
	// IdleTimeouts sets a pool member's idle timeout to its pool's
	// member_idle_timeout. Nil when self-hosted: no machine sleeps there.
	// forge:optional-dep
	IdleTimeouts MemberIdleTimeouts
	// Names renames a machine at the control plane (RenameMachine). Nil
	// without one: the control plane owns machine names, so there is
	// nothing to rename them in.
	// forge:optional-dep
	Names MachineNames
	// Releases is the latest reliant release, which ListDaemons and
	// GetDaemon hold each attached machine's build against (latest_version,
	// update_available). Nil claims nothing about any machine's build.
	// forge:optional-dep
	Releases LatestReleases
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("daemon_registry: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("daemon_registry: Deps.Config is required")
	}
	if d.Repo == nil {
		return fmt.Errorf("daemon_registry: Deps.Repo is required")
	}
	if d.Pools == nil {
		return fmt.Errorf("daemon_registry: Deps.Pools is required")
	}
	if d.Mirror == nil {
		return fmt.Errorf("daemon_registry: Deps.Mirror is required")
	}
	return nil
}

// Service implements the daemon_registry Connect RPC service: daemon
// registry queries (list/get/resolve/resume) and the relays to an attached
// machine. Daemon credentials are `rlat_` access tokens managed through
// TokenService.
type Service struct {
	reliantv1connect.UnimplementedDaemonRegistryServiceHandler
	deps Deps
}

// New creates a new daemon_registry service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	return &Service{deps: deps}, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "daemon_registry"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := reliantv1connect.NewDaemonRegistryServiceHandler(s, opts...)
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
var _ = pb.File_reliant_v1_daemon_registry_proto
