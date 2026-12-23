// Copyright (c) 2025 Reliant Labs

package app

import (
	"github.com/reliant-labs/forge/pkg/serverkit"

	grpcserver "github.com/reliant-labs/reliant/internal/grpc"
	"github.com/reliant-labs/reliant/internal/previewtunnel"
)

// The gateway root's field order is its STOP order: the first field stops
// first. That order is the daemon hand-over, and it is load-bearing
// (TestGatewayStopsTheHandOverFirst):
//
//  1. managed_reconciler: outbound gateway→daemon dials stop first, so the
//     connector does not redial a daemon this replica is about to drop.
//  2. daemon_listener: its drain is make-before-break. As it begins, every
//     ConnectDaemon stream hands its daemon over (tools_daemon's
//     handOverOnDrain: stop routing here, then GatewayDrain naming the
//     drain's hard deadline); the daemon opens a stream to a replica that is
//     already serving and closes this one once nothing is in flight on it.
//     The drain waits for that, and ends what is still open at the deadline
//     with Unavailable, the daemon's redial signal. The same drain moves
//     every preview tunnel (ConnectPreviewTunnel streams are on this
//     listener): each stops answering its lookup and sends yamux GoAway, and
//     ends once the requests in flight on it have finished.
//  3. preview_tunnel_listener: the HTTP side of those tunnels, which
//     workspace-proxy forwards to. It drains AFTER the daemon listener, so a
//     request in flight through a draining tunnel still has its listener.
//  4. activity_subscriber, disconnect_subscriber, tool_bridge,
//     state_derivation: the NATS sides, after no daemon stream is left to
//     route to. The disconnect subscriber outlives the drain, so a daemon
//     whose credential is revoked mid-drain still has its stream ended.
//  5. tools_daemon_sweeper: ends anything the service still holds (an
//     outbound connection), and stops the stale-connection sweeper; then
//     preview_tunnels ends any tunnel still open.
//
// Then the infrastructure, each after everything that uses it: the
// user-updates hub, NATS, the database. The probe listener (HEALTH_PORT)
// answers for the whole of boot and drain: the readiness paths say
// "draining" from the first moment of the stop.
//
// The gateway never migrates: the api-server owns the schema, and the
// database provider waits for it (migrate=wait).

// Gateway's doc comment is `reliant server gateway`'s help (roots_gen.go):
// the first paragraph its Short, the rest its Long.

// Run the daemon connection gateway
//
// Starts the daemon gateway that manages bidirectional gRPC streams to
// tools-daemon processes. Routes tool execution requests from API servers
// and Temporal workers to the correct daemon via NATS.
//
// Designed to run as few stateful replicas.
//
//forge:root gateway command=server,gateway migrate=wait
type Gateway struct {
	Reconciler *ManagedReconciler
	Daemon     *grpcserver.DaemonListener
	// PreviewTunnel is the preview tunnel listener (PREVIEW_TUNNEL_PORT),
	// draining after the daemon listener whose tunnels it forwards through.
	PreviewTunnel *previewtunnel.Listener
	Activity      *ActivitySubscriber
	// Disconnects ends a daemon's established stream on the control plane's
	// disconnect command (credential revoked, operator removed from the org).
	Disconnects *DisconnectSubscriber
	// Listeners registers after the bridge (and stops with nothing: it has
	// no lifecycle of its own).
	Listeners   *ConnectionListeners
	Bridge      *ToolBridge
	Derivation  *StateDerivation
	ToolsDaemon *ToolsDaemonSweeper
	// FlowHealth serves /flow-health on the probe surface.
	FlowHealth *FlowHealth
	// Pprof is off unless PPROF_ADDR names an address; it stops last, so a
	// profile can be taken through the whole drain.
	Pprof *serverkit.Pprof
}
