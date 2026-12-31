package tools_daemon

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	reliantv1connect "github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/observability"
	"github.com/reliant-labs/reliant/internal/projectaccess"
	"github.com/reliant-labs/reliant/internal/streaming"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/pkg/daemonwire"
)

// Deps holds dependencies for the tools_daemon service. The daemon-gateway
// (the gateway root of internal/app's composition graph) constructs it and
// serves it on its own daemon listener (internal/grpc/daemon_listener.go), not
// on the API server.
// The rpc methods on *Service are where this service's logic lives; see the
// forge `api` / `services` skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config

	// Repo holds what the gateway learns from its daemons: the daemon rows,
	// their attachment leases, the projects and project configs they
	// report (deps.go).
	Repo Repository
	// Refetch tells the user\'s clients to re-read what a write changed
	// (UserRefetch, deps.go).
	Refetch UserRefetch
	// Attachments is the lease each connected daemon holds and what its
	// heartbeats record on it (Attachments, deps.go). Without it no lease is
	// written, renewed or released: the in-memory routing alone.
	// forge:optional-dep
	Attachments Attachments
	// Samples keeps what every connected machine reported over time
	// (MachineSamples, deps.go). Without it no history is kept and no machine
	// alert is raised.
	// forge:optional-dep
	Samples MachineSamples
	// Drives keeps the wear and health of the machines' drives
	// (MachineDrives, deps.go). Without it none is kept, and no daemon is
	// told it may use sudo.
	// forge:optional-dep
	Drives MachineDrives
	// DeletedChats says which of the chats whose background commands a machine
	// still runs were deleted (DeletedChats, deps.go). Without it no daemon is
	// told, and such a command runs on.
	// forge:optional-dep
	DeletedChats DeletedChats
	// LocalModels stores the inventory a daemon publishes (LocalModels,
	// deps.go). Without it inventories are not stored.
	// forge:optional-dep
	LocalModels LocalModels
	// Projects resolves the project a machine reports by its path or remote
	// (ProjectLookups, deps.go).
	Projects ProjectLookups
	// Access reads a project only when the machine's owner may write it: owner
	// and org decided together (projectaccess).
	Access projectaccess.Service
	// Installs is the machine's checkout rows (ProjectDaemons, deps.go).
	Installs ProjectDaemons
	// Catalogs stores the project config snapshots a machine pushes
	// (MachineCatalogs, deps.go).
	Catalogs MachineCatalogs
	// Checkouts is the machine's checkout lock and detachments
	// (store.ProjectDaemonDetachmentExtStore).
	Checkouts MachineCheckouts
	// Dismissals is the folders of the projects the user deleted
	// (ProjectPathDismissals, deps.go): a machine's report of one creates no
	// project. Without it a deleted project's folder is re-created as a
	// project once its purge ran.
	// forge:optional-dep
	Dismissals ProjectPathDismissals
	// Pools holds the machine pools and the durable labels a daemon declares.
	Pools MachinePools
	// UserUpdateHub forwards daemon heartbeats, list changes and local-model
	// inventories to the owner's web clients as ephemeral user updates.
	// Without it they are not published.
	// forge:optional-dep
	UserUpdateHub UserUpdatePublisher
	// StatePublisher emits daemon.v1.state.* lifecycle events. Without it
	// they are not emitted.
	// forge:optional-dep
	StatePublisher LifecyclePublisher
	// ResultPublisher delivers a tool result that arrives with no waiter in
	// this process — its request was forwarded by another replica, or over
	// an earlier stream that has since dropped — to the worker waiting on
	// the request's result subject. Without it such a result is dropped and
	// left unacknowledged, so the daemon keeps it for the next stream.
	// forge:optional-dep
	ResultPublisher ToolResultPublisher
	// MachineStats selects the self-hosted machines whose heartbeat stats
	// the gateway logs as machine health lines (tools_daemon_machine_stats.go).
	// The zero value selects none.
	MachineStats MachineStatsSelection
	// ClientVersions is the client version policy
	// (ServerProcessConfig.client_versions); the gateway holds registering
	// daemons to its daemon floor (version_floor.go). nil is no floor.
	// forge:optional-dep
	ClientVersions *configv1.ClientVersionPolicy
	// Releases is the latest reliant release, which each attached daemon's
	// build is held against: reliant_daemon_fleet_lag and the warning for a
	// daemon far behind it (daemon_lag.go). Nil compares nothing: every
	// daemon counts as unknown.
	// forge:optional-dep
	Releases LatestReleases
	// Memories imports the agent-written memory files a snapshot carries
	// into the memory store (FileMemoryImporter, deps.go). Without it they
	// are not imported.
	// forge:optional-dep
	Memories FileMemoryImporter
	// TraceRelay forwards the spans daemons relay over their stream
	// to the collector this gateway exports to (tools_daemon_trace_relay.go).
	// Nil drops them.
	// forge:optional-dep
	TraceRelay TraceRelay
	// PreviewTunnels holds the preview tunnels self-hosted machines open
	// (ConnectPreviewTunnel; internal/previewtunnel), and ends a machine's on
	// the disconnect command with its tool stream. Nil answers
	// ConnectPreviewTunnel as Unimplemented, as a gateway that predates it.
	// forge:optional-dep
	PreviewTunnels PreviewTunnels
}

// ToolResultPublisher publishes a tool result to the worker waiting for it.
// *toolexec.ToolResultPublisher implements it. It returns only once the
// result is safely on its way: the daemon forgets a result as soon as it is
// acknowledged, and the acknowledgement follows this call.
type ToolResultPublisher interface {
	PublishToolResult(ctx context.Context, userID, daemonID string, resp *toolexec.ToolExecutionResponse) error
}

// DaemonDrainListener is told, per held daemon stream, that this replica has
// started draining, before the daemon is told to move. Optional on a
// connection listener; *toolexec.NATSToolBridge implements it, to stop routing
// the daemon's new requests here.
type DaemonDrainListener interface {
	OnDaemonDraining(userID, daemonID string)
}

// UserUpdatePublisher publishes one ephemeral user update.
// streaming.UpdateHub[db.UserUpdate] implements it.
type UserUpdatePublisher interface {
	Publish(ctx context.Context, event streaming.UpdateEvent[db.UserUpdate])
}

// LifecyclePublisher emits a daemon's daemon.v1.state.* lifecycle events.
// *daemonstate.Publisher implements it.
type LifecyclePublisher interface {
	// Each carries ctx's trace context on the event, for a consumer to link
	// to (daemonstate.Publisher.publish).
	Connected(ctx context.Context, daemonID, userID, daemonType string, build daemonwire.Build)
	Disconnected(ctx context.Context, daemonID, userID, daemonType string)
	Activity(ctx context.Context, daemonID, userID, daemonType, reason string)
	// UpgradeChanged publishes the upgrade state the daemon changed to, as
	// an upgrade event (upgrade.go).
	UpgradeChanged(ctx context.Context, daemonID, userID, daemonType string, upgrade daemonwire.Upgrade)
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("tools_daemon: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("tools_daemon: Deps.Config is required")
	}
	if d.Repo == nil {
		return fmt.Errorf("tools_daemon: Deps.Repo is required")
	}
	if d.Refetch == nil {
		return fmt.Errorf("tools_daemon: Deps.Refetch is required")
	}
	if d.Checkouts == nil {
		return fmt.Errorf("tools_daemon: Deps.Checkouts is required")
	}
	if d.Catalogs == nil {
		return fmt.Errorf("tools_daemon: Deps.Catalogs is required")
	}
	if d.Projects == nil {
		return fmt.Errorf("tools_daemon: Deps.Projects is required")
	}
	if d.Access == nil {
		return fmt.Errorf("tools_daemon: Deps.Access is required")
	}
	if d.Installs == nil {
		return fmt.Errorf("tools_daemon: Deps.Installs is required")
	}
	if d.Pools == nil {
		return fmt.Errorf("tools_daemon: Deps.Pools is required")
	}
	return nil
}

// Service implements the tools_daemon Connect RPC service: bidirectional
// streaming for tool execution. It manages daemon connections and routes
// tool requests/responses.
type Service struct {
	reliantv1connect.UnimplementedToolsDaemonServiceHandler
	deps Deps

	// Active daemon connections, keyed by daemonID.
	connections map[string]*daemonConnection
	// Secondary index: userID → list of connected daemonIDs.
	userDaemons map[string][]string
	mu          sync.RWMutex

	// listeners are notified (outside the mutex) when daemons connect/disconnect.
	listeners   []toolexec.DaemonConnectionListener
	listenersMu sync.RWMutex

	// now returns the current time. Overridable for tests; defaults to
	// time.Now (UTC). Used by the stale-connection sweeper so tests can
	// jump the clock without sleeping.
	now func() time.Time

	// draining is set once the first hand-over has run (handOver): this
	// replica is shutting down and refuses new daemon streams, so a daemon moving off it (or one
	// the load balancer has not yet stopped sending) goes to a live replica.
	draining atomic.Bool

	// logMachineStats writes one machine health or machine volume line;
	// logging.InfoContext, which tests replace to capture the lines.
	logMachineStats func(ctx context.Context, msg string, args ...any)
	// logFarBehind writes the warning for a daemon far behind the latest
	// release (warnIfFarBehind); logging.WarnContext, which tests replace.
	logFarBehind func(ctx context.Context, msg string, args ...any)

	// nestedPasses is the nested-clone pass running for each connection and
	// checkout on this gateway (cloneNestedReposAsync), under nestedMu.
	nestedPasses map[nestedPassKey]*nestedPassState
	nestedMu     sync.Mutex

	// forgeFactsWait overrides the legacy poller's interval wait in tests.
	forgeFactsWait func(context.Context, time.Duration) bool

	// traceRelay forwards the spans daemons relay; nil without
	// Deps.TraceRelay (tools_daemon_trace_relay.go).
	traceRelay *traceRelayQueue
}

// New creates a new tools_daemon service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
// Daemon connection routability is derived from the daemon_attachment
// table, so no background monitor is required; Start runs the
// stale-connection sweeper.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	svc := newService(deps)
	observability.SetDaemonFleetSource(svc.fleetBuilds)
	observability.SetDaemonFleetLagSource(svc.fleetLag)
	return svc, nil
}

// newService builds the service's connection state around deps. Tests of
// the in-memory routing alone build it with no Repo; the lease and
// list-changed writes skip a nil one.
func newService(deps Deps) *Service {
	return &Service{
		deps:        deps,
		connections: make(map[string]*daemonConnection),
		userDaemons: make(map[string][]string),
		now:         func() time.Time { return time.Now().UTC() },

		logMachineStats: logging.InfoContext,
		logFarBehind:    logging.WarnContext,
		traceRelay:      newTraceRelayQueue(deps.TraceRelay),
	}
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "tools_daemon"
}

// Register registers the service handlers with the HTTP mux. ConnectDaemon
// stops its stream's reader before it returns by aborting the request body
// (serverkit.AbortReceive), which the serverkit listener the mux is served by
// makes possible; it refuses a stream served any other way.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := reliantv1connect.NewToolsDaemonServiceHandler(s, opts...)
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
var _ = pb.File_reliant_v1_tools_daemon_proto
