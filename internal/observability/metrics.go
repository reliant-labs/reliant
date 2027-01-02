// Copyright (c) 2025 Reliant Labs
//
// Process-global instrumentation. The exported vars are the collectors and
// registry the process registers once at init and updates from everywhere; a
// getter returns the same pointer and hides nothing. Behind an interface these
// would still be the single global sink they are today.
//
//forge:exclude-contract: OpenTelemetry/Prometheus provider setup and label-safety helpers; process-global by design
package observability

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
)

// ─── Egress limiter ─────────────────────────────────────────────────────────

var (
	// EgressLimitedTotal counts egress tool calls the limiter refused
	// (internal/egresslimit), by tool and which limit tripped.
	EgressLimitedTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "egress",
			Name:      "limited_total",
			Help:      "Egress tool calls refused by the egress limiter, by tool and limit scope.",
		},
		[]string{"tool", "scope"},
	)

	// WebSearchRequestsTotal counts websearch calls that reached for the
	// search provider, by outcome: ok, empty (answered with no results),
	// blocked (the provider refused us as a bot or for our rate) or error.
	WebSearchRequestsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "websearch",
			Name:      "requests_total",
			Help:      "Web searches sent to the search provider, by provider and outcome (ok, empty, blocked, error).",
		},
		[]string{"provider", "outcome"},
	)
)

// ─── Client versions ────────────────────────────────────────────────────────

var (
	// ClientVersionTotal counts reliant.v1 calls by the client kind their
	// Reliant-Client header names (internal/clientversion) and what the
	// server made of it: met, below (observed, enforce off), refused,
	// no_floor, unparseable, unidentified, unidentified_refused,
	// legacy_not_found (the API edge's 404 for a pre-header bundle). kind is
	// one of the six kinds, "unknown" for a header that does not parse, or
	// "none" for no header. It is the evidence for turning enforcement on.
	ClientVersionTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "client",
			Name:      "version_total",
			Help:      "reliant.v1 calls by Reliant-Client kind and outcome (met, below, refused, no_floor, unparseable, unidentified, unidentified_refused, legacy_not_found).",
		},
		[]string{"kind", "outcome"},
	)
)

// ─── Daemon link liveness ───────────────────────────────────────────────────
//
// A daemon that registers has proven only that its stream opened. The gateway
// probes the stream with a no-op round trip before fanning connect-time work
// out to it (internal/handlers/tools_daemon/link_liveness.go); these say how
// long that takes and how often the work had to wait.

var (
	// DaemonLinkProbeSeconds is the round trip of the gateway's no-op probe
	// of a daemon's stream, by outcome: ok, slow (answered, but too slowly
	// to fan work out to), failed (no answer within the probe's timeout).
	DaemonLinkProbeSeconds = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "reliant",
			Subsystem: "daemon",
			Name:      "link_probe_seconds",
			Help:      "Round trip of the gateway's no-op probe of a daemon stream, by outcome (ok, slow, failed).",
			Buckets:   []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10},
		},
		[]string{"outcome"},
	)
	// DaemonReconnectLatencySeconds is how long after registering a daemon
	// stream became usable: its first completed command round trip
	// (stage=first_round_trip) and its link ready for connect-time work
	// (stage=ready).
	DaemonReconnectLatencySeconds = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "reliant",
			Subsystem: "daemon",
			Name:      "reconnect_latency_seconds",
			Help:      "Time from a daemon's registration to its first completed command round trip (stage=first_round_trip) and to its link being ready for connect-time work (stage=ready).",
			Buckets:   []float64{0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 30, 60, 120, 300, 900},
		},
		[]string{"stage"},
	)
	// DaemonConnectWorkDeferredTotal counts connect-time passes deferred
	// because the daemon's link was not ready, by reason: probe_failed,
	// probe_slow, reconcile_interrupted (a reconcile command hit a transport
	// failure mid-pass).
	DaemonConnectWorkDeferredTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "daemon",
			Name:      "connect_work_deferred_total",
			Help:      "Connect-time work deferred because the daemon's link was not ready, by reason (probe_failed, probe_slow, reconcile_interrupted).",
		},
		[]string{"reason"},
	)
	// DaemonCommandsHeldTotal counts daemon commands the gateway held for a
	// stream that had not answered anything yet, or that had gone quiet, by
	// outcome: released (the daemon was heard from and the command was sent)
	// or reconnecting (it was not in time, and the command was answered
	// unsent).
	DaemonCommandsHeldTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "daemon",
			Name:      "commands_held_total",
			Help:      "Daemon commands held for a stream that had not answered yet, by outcome (released, reconnecting).",
		},
		[]string{"outcome"},
	)
	// DaemonRecoveryAdmissionRefusedTotal counts work a daemon refused while
	// it finalized a worktree's recovery (toolexec.ErrRecoveryFinalizing), by
	// kind: command (a daemon command) or tool_call. Callers retry, so the
	// refusal is logged below ERROR; a rate that does not fall back to zero
	// is a finalization that is stuck.
	DaemonRecoveryAdmissionRefusedTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "daemon",
			Name:      "recovery_admission_refused_total",
			Help:      "Daemon work refused while a worktree recovery was finalizing, by kind (command, tool_call).",
		},
		[]string{"kind"},
	)
	// DaemonVersionFloorTotal counts daemons that registered below the
	// daemon version floor (ClientVersionPolicy.daemon), by what the gateway
	// did: restart_requested (sent RestartRequested), refused (enforce on,
	// and the daemon predates RestartRequested) or observed (logged only:
	// enforce off, or a managed machine the observe phase does not drain).
	DaemonVersionFloorTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "daemon",
			Name:      "version_floor_total",
			Help:      "Daemons that registered below the daemon version floor, by outcome (restart_requested, refused, observed).",
		},
		[]string{"outcome"},
	)
)

// ─── Terminal output ────────────────────────────────────────────────────────
//
// A terminal's output stream is lossless or it ends: a hop whose consumer
// stays full past its bound ends the session with an error the browser shows,
// instead of dropping bytes (which corrupts escape sequences and TUIs).

var (
	// TerminalOutputOverflowTotal counts terminal sessions ended because a
	// hop's output consumer fell behind, by stage: gateway (the gateway's
	// subscriber queue toward NATS), api (the api-server's queue toward the
	// websocket), nats (the api-server's NATS subscription itself dropped
	// messages as a slow consumer).
	TerminalOutputOverflowTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "terminal",
			Name:      "output_overflow_total",
			Help:      "Terminal sessions ended because an output consumer fell behind, by stage (gateway, api, nats).",
		},
		[]string{"stage"},
	)
)

// ─── HTTP Metrics ───────────────────────────────────────────────────────────

var (
	HTTPRequestsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "http",
			Name:      "requests_total",
			Help:      "Total HTTP requests by method, path, and status code.",
		},
		[]string{"method", "path", "status"},
	)
	HTTPRequestDuration = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "reliant",
			Subsystem: "http",
			Name:      "request_duration_seconds",
			Help:      "HTTP request latency in seconds.",
			Buckets:   prometheus.DefBuckets,
		},
		[]string{"method", "path", "status"},
	)
	HTTPInFlight = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Namespace: "reliant",
			Subsystem: "http",
			Name:      "in_flight_requests",
			Help:      "Number of in-flight HTTP requests.",
		},
	)
)

// ─── gRPC / ConnectRPC Metrics ──────────────────────────────────────────────

var (
	GRPCRequestsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "grpc",
			Name:      "requests_total",
			Help:      "Total gRPC/ConnectRPC requests by service, method, and status code.",
		},
		[]string{"service", "method", "code"},
	)
	GRPCRequestDuration = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "reliant",
			Subsystem: "grpc",
			Name:      "request_duration_seconds",
			Help:      "gRPC/ConnectRPC request latency in seconds.",
			Buckets:   prometheus.DefBuckets,
		},
		[]string{"service", "method", "code"},
	)
	GRPCInFlight = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Namespace: "reliant",
			Subsystem: "grpc",
			Name:      "in_flight_requests",
			Help:      "Number of in-flight gRPC/ConnectRPC requests.",
		},
	)
	SlowRPCTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "grpc",
			Name:      "slow_rpc_total",
			Help:      "Unary RPCs flagged by the slow-RPC watchdog, by procedure and stage (in_flight = still running past the threshold, completed = finished but slow).",
		},
		[]string{"procedure", "stage"},
	)
)

// ─── NATS Metrics ───────────────────────────────────────────────────────────

var (
	NATSPublishTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "nats",
			Name:      "publish_total",
			Help:      "Total NATS messages published by subject pattern.",
		},
		[]string{"subject"},
	)
	NATSReceiveTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "nats",
			Name:      "receive_total",
			Help:      "Total NATS messages received by subject pattern.",
		},
		[]string{"subject"},
	)
	NATSRequestDuration = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "reliant",
			Subsystem: "nats",
			Name:      "request_duration_seconds",
			Help:      "NATS request-reply latency in seconds.",
			Buckets:   prometheus.DefBuckets,
		},
		[]string{"subject"},
	)
	NATSErrorsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "nats",
			Name:      "errors_total",
			Help:      "Total NATS operation errors by subject and error type.",
		},
		[]string{"subject", "error_type"},
	)
	// NATSSubscriptionsRefused is how many subscriptions the NATS server has
	// refused and this process is still re-subscribing (natsutil.
	// SubscribeWithRecovery), by subject pattern. A permissions roll that
	// lands after the process started holds it above zero for a few seconds;
	// minutes means a grant is missing from control-plane
	// deploy/nats/permissions.yaml.
	NATSSubscriptionsRefused = newGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "reliant",
			Subsystem: "nats",
			Name:      "subscriptions_refused",
			Help:      "Subscriptions the NATS server refused that are not active yet and are being retried, by subject pattern.",
		},
		[]string{"subject"},
	)
	// NATSSubscriptionRefusalsTotal counts the server's refusals of those
	// subscriptions, one per attempt.
	NATSSubscriptionRefusalsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "nats",
			Name:      "subscription_refusals_total",
			Help:      "NATS subscription attempts the server refused (permissions violation), by subject pattern.",
		},
		[]string{"subject"},
	)
)

// ─── Database Metrics ───────────────────────────────────────────────────────

var (
	DBQueryDuration = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "reliant",
			Subsystem: "db",
			Name:      "query_duration_seconds",
			Help:      "Database query latency in seconds.",
			Buckets:   prometheus.DefBuckets,
		},
		[]string{"operation", "driver"},
	)
	DBErrorsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "db",
			Name:      "errors_total",
			Help:      "Total database errors by operation.",
		},
		[]string{"operation", "driver"},
	)
	DBPendingWrites = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Namespace: "reliant",
			Subsystem: "db",
			Name:      "pending_writes",
			Help:      "Number of pending database write operations.",
		},
	)
	DBPeakPendingWrites = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Namespace: "reliant",
			Subsystem: "db",
			Name:      "peak_pending_writes",
			Help:      "Peak number of pending database write operations.",
		},
	)
)

// ─── LLM Metrics ────────────────────────────────────────────────────────────

var (
	LLMRequestsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "llm",
			Name:      "requests_total",
			Help:      "Total LLM API requests by provider and status.",
		},
		[]string{"provider", "status"},
	)
	LLMRequestDuration = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "reliant",
			Subsystem: "llm",
			Name:      "request_duration_seconds",
			Help:      "LLM API request latency in seconds.",
			Buckets:   []float64{0.1, 0.5, 1, 2, 5, 10, 30, 60, 120, 300},
		},
		[]string{"provider"},
	)
	LLMTokensTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "llm",
			Name:      "tokens_total",
			Help:      "Total LLM tokens used by provider and direction.",
		},
		[]string{"provider", "direction"}, // direction: "input" or "output"
	)
	LLMStreamDuration = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "reliant",
			Subsystem: "llm",
			Name:      "stream_duration_seconds",
			Help:      "LLM streaming response duration in seconds.",
			Buckets:   []float64{1, 5, 10, 30, 60, 120, 300, 600},
		},
		[]string{"provider"},
	)
)

// ─── Chat Hold Metrics ──────────────────────────────────────────────────────

// ChatHoldsOverdue is the chats on hold that still ran ten minutes after they
// should have stopped, as the last pass of this process found them. Only the
// worker that made the pass has the newest number: read the maximum.
var ChatHoldsOverdue = prometheus.NewGauge(
	prometheus.GaugeOpts{
		Namespace: "reliant",
		Subsystem: "chat_holds",
		Name:      "overdue",
		Help:      "Chats on hold that still run ten minutes after they should have stopped. Per process, from its last pass: take the maximum.",
	},
)

// ─── Dead-End Error Metrics ─────────────────────────────────────────────────

var (
	DeadEndErrorsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Name:      "dead_end_errors_total",
			Help:      "Errors that are logged but not propagated to callers. level is error, warn, or user_error: a user error (error_class=user), which the error-class policy logs at INFO.",
		},
		[]string{"level", "package", "message"},
	)
	StreamingErrorsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "streaming",
			Name:      "errors_total",
			Help:      "Streaming delta errors by type.",
		},
		[]string{"error_type"},
	)
	// ToolPlacementTotal counts calls of PlacementPreferDaemon tools by where
	// they ran (daemon or server) and, for the server, why (fallback reason;
	// "" when the server was not a fallback).
	ToolPlacementTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "tool_execution",
			Name:      "placement_total",
			Help:      "Calls of prefer-daemon tools by tool, where they ran and why the server ran them.",
		},
		[]string{"tool", "ran_at", "reason"},
	)
	ToolExecutionErrorsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "tool_execution",
			Name:      "errors_total",
			Help:      "Tool execution errors by type.",
		},
		[]string{"error_type"},
	)
)

// ─── Workflow Reconciler Metrics ────────────────────────────────────────────

var (
	// ReconcilerAnomaliesTotal counts anomalies the workflow reconciler
	// detected and/or repaired, labeled by anomaly class:
	//   stuck_reset              - lost task recovered via workflow reset
	//   wedge_terminated         - workflow task failing forever; terminated
	//   lost_workflow_repaired   - workflow gone from Temporal; DB repaired
	//   progress_stall_detected  - running workflow with no pending work and
	//                              no history growth past the detection window
	//   progress_stall_confirmed - stall persisted through the confirmation
	//                              window; terminated + marked failed
	//   reset_failed_terminated  - stuck-task reset failed; terminate fallback
	//   reset_attempts_exhausted - reset-attempt guard gave up (repeated resets
	//                              made no progress); terminate + coarse-restart
	//   orphaned_agent_messages_resolved
	//                            - mailbox rows queued for a thread that exited
	//                              before draining them; marked undelivered
	//   orphan_thread_reaped     - thread whose workflow is terminal but the
	//                              thread itself was still running/paused;
	//                              moved to the workflow's status. The run
	//                              ended by running workflow code, so a
	//                              cascade was missed: a bug
	//   orphan_thread_reaped_after_terminate
	//                            - the same repair after Temporal stopped the
	//                              run outright (terminate, timeout), when no
	//                              code could cascade. Expected; logged at INFO
	//   orphan_descendant_reaped - workflow whose parent is terminal but which
	//                              was still running/paused; moved to the
	//                              ancestor's status. The run ended by running
	//                              workflow code, so a cascade was missed: a bug
	//   orphan_descendant_reaped_after_terminate
	//                            - the same repair after Temporal stopped the
	//                              run outright. Expected; logged at INFO
	//   silent_terminal_drift    - run ended terminally in Temporal without
	//                              ever reporting it, although its own code ran
	//                              to that end; DB repaired and the user
	//                              notified. A missed report: a bug
	//   silent_terminal_drift_expected
	//                            - the same repair where nothing could have
	//                              reported it: Temporal stopped the run
	//                              outright (terminate, timeout), or the failure
	//                              that ended it is the user's to act on.
	//                              Expected; logged at INFO
	//   stranded_start_failed    - PENDING root whose launch committed but
	//                              whose run never reached Temporal within the
	//                              bound, with no failed start recorded (the
	//                              launcher died or lost the write); recorded
	//                              as a failed start
	//   stranded_start_repaired  - the same PENDING root, but Temporal has its
	//                              run: the launch's mark-active was lost;
	//                              moved to ACTIVE
	//   stall_watchdog_detected  - the stall watchdog (reconciler.stall_watchdog
	//                              = report) found a running run with nothing in
	//                              flight and no progress past its threshold;
	//                              recorded, nothing changed
	//   stall_watchdog_terminated
	//                            - the same, in enforce: the execution was
	//                              stopped through the run's cancel path
	// Every increment of the fault classes is paired with an ERROR log (an
	// issue); alert on any sustained non-zero rate of those.
	ReconcilerAnomaliesTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "reconciler",
			Name:      "anomalies_total",
			Help:      "Workflow reconciler anomalies by class (stuck_reset, wedge_terminated, lost_workflow_repaired, progress_stall_detected, progress_stall_confirmed, reset_failed_terminated, reset_attempts_exhausted, orphaned_agent_messages_resolved, stranded_background_spawn_repaired, stranded_background_spawn_undeliverable, orphan_descendant_reaped, orphan_descendant_reaped_after_terminate, orphan_thread_reaped, orphan_thread_reaped_after_terminate, silent_terminal_drift, silent_terminal_drift_expected, backgrounded_process_closed, stranded_start_failed, stranded_start_repaired, stall_watchdog_detected, stall_watchdog_terminated).",
		},
		[]string{"class"},
	)
)

// ─── Workflow Resume Metrics ────────────────────────────────────────────────

var (
	// WorkflowResumeOutcomeTotal counts how an interrupted run's resume was
	// served, by outcome:
	//   reset_replay              - reset-and-replay SUCCEEDED. Temporal
	//                               replayed the recorded history and rebuilt
	//                               the entire nested engine stack, including
	//                               in-memory node outputs. The good path.
	//   history_limit_exceeded    - the run was at Temporal's per-execution
	//                               history cap. Reset structurally CANNOT
	//                               help: it forks from inside the oversized
	//                               history. Fell back to coarse restart.
	//   no_replayable_history     - ghost execution: past retention, never
	//                               recorded, or not in an eligible state.
	//   reset_attempts_exhausted  - the bounded guard gave up after repeated
	//                               resets made no forward progress.
	//   reset_error               - the reset itself failed unexpectedly.
	//   replay_diverged           - the run's last workflow task failed
	//                               TMPRL1100: the current code cannot replay
	//                               its history, so any reset re-wedges.
	//                               Fell back to coarse restart.
	//
	// THIS COUNTER DECIDES WHETHER THE POSITION STACK'S READ SIDE IS BUILT.
	// The position stack is only worth reading for runs that replay cannot
	// serve, which is precisely the three non-reset_replay fallback labels.
	// If reset_replay dominates in practice, the correct outcome is to keep
	// reset-and-replay as THE resume mechanism and leave the stack as
	// diagnostics. Read it as a ratio, not an absolute:
	//
	//   sum(reliant_workflow_resume_outcome_total{outcome!="reset_replay"})
	//     / sum(reliant_workflow_resume_outcome_total)
	//
	// Every increment is paired with a structured log carrying the same
	// outcome label, so the same ratio is recoverable from logs alone where
	// Prometheus is not scraped (single-user desktop installs).
	WorkflowResumeOutcomeTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "workflow",
			Name:      "resume_outcome_total",
			Help:      "Interrupted-workflow resume attempts by outcome (reset_replay, history_limit_exceeded, no_replayable_history, reset_attempts_exhausted, reset_error, replay_diverged). Non-reset_replay outcomes are the cases a position stack would have to serve.",
		},
		[]string{"outcome"},
	)
)

// ─── Temporal Metrics ───────────────────────────────────────────────────────

var (
	TemporalWorkflowsTotal = newCounterVec(
		prometheus.CounterOpts{
			Namespace: "reliant",
			Subsystem: "temporal",
			Name:      "workflows_total",
			Help:      "Total Temporal workflow executions by type and status.",
		},
		[]string{"workflow_type", "status"},
	)
	TemporalActivityDuration = newHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "reliant",
			Subsystem: "temporal",
			Name:      "activity_duration_seconds",
			Help:      "Temporal activity execution duration in seconds.",
			Buckets:   []float64{0.01, 0.05, 0.1, 0.5, 1, 5, 10, 30, 60},
		},
		[]string{"activity_type"},
	)
)

// initMetrics registers all Prometheus collectors with the global registry.
func initMetrics() {
	// Standard Go runtime and process collectors.
	Registry.MustRegister(collectors.NewGoCollector())
	Registry.MustRegister(collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))

	// Application metrics.
	Registry.MustRegister(daemonFleetCollector{})
	Registry.MustRegister(daemonFleetLagCollector{})
	Registry.MustRegister(
		// HTTP
		HTTPRequestsTotal,
		HTTPRequestDuration,
		HTTPInFlight,
		// gRPC
		GRPCRequestsTotal,
		GRPCRequestDuration,
		GRPCInFlight,
		SlowRPCTotal,
		// NATS
		NATSPublishTotal,
		NATSReceiveTotal,
		NATSRequestDuration,
		NATSErrorsTotal,
		NATSSubscriptionsRefused,
		NATSSubscriptionRefusalsTotal,
		// Egress
		EgressLimitedTotal,
		WebSearchRequestsTotal,
		// Authentication: reliant_auth_credentials_total is an OTel instrument
		// (internal/auth/authmetrics), served here through gatherOTelMetrics.
		// Client versions
		ClientVersionTotal,
		// Daemon link liveness
		DaemonLinkProbeSeconds,
		DaemonReconnectLatencySeconds,
		DaemonConnectWorkDeferredTotal,
		DaemonCommandsHeldTotal,
		DaemonRecoveryAdmissionRefusedTotal,
		DaemonVersionFloorTotal,
		// Terminal output
		TerminalOutputOverflowTotal,
		// DB
		DBQueryDuration,
		DBErrorsTotal,
		DBPendingWrites,
		DBPeakPendingWrites,
		// Chat holds
		ChatHoldsOverdue,
		// LLM
		LLMRequestsTotal,
		LLMRequestDuration,
		LLMTokensTotal,
		LLMStreamDuration,
		// Dead-end errors
		DeadEndErrorsTotal,
		StreamingErrorsTotal,
		ToolExecutionErrorsTotal,
		ToolPlacementTotal,
		// Reconciler
		ReconcilerAnomaliesTotal,
		// Workflow resume
		WorkflowResumeOutcomeTotal,
		// Temporal
		TemporalWorkflowsTotal,
		TemporalActivityDuration,
		// Pipeline server actions
		PipelineGitHubWrites,
		// Waits (wait_for)
		WaitsOpen,
		WaitsRegistered,
		WaitsResolved,
		WaitDetectLatency,
		WaitDeliverLatency,
		WaitPolls,
		WaitDeliveryRetries,
		WaitNudges,
		WaitRateLimited,
		// Trigger inbox
		TriggerDeliveryOutcomes,
		TriggerDeliveryRejections,
	)
}
