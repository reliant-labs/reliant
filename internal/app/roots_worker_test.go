// Copyright (c) 2025 Reliant Labs
package app

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

// The worker stops taking work first: the Temporal worker's Drain is what
// releases in-flight activities (workersetup.Worker), so it runs before
// anything those activities use is stopped. Then the loops, then the account
// recorder the activities record into, then the infrastructure, each after
// everything that uses it. The probe listener answers for the whole of it.
//
// This is today's stop order, node for node, from before the worker was a
// root (serverworker's workerNodes, and the deferred closes after it).
func TestWorkerStopsTakingWorkFirst(t *testing.T) {
	plan := PlanWorker()
	require.Equal(t, []string{
		"temporal_worker",
		"workflow_event_relay",
		// The webhook relay is a loop like the workflow-event relay: an
		// outbox row it has not fanned out stays for another worker's.
		"webhook_relay",
		"trigger_delivery_relay",
		// The record_due due scan is a loop like the relay; a record it
		// has not fired stays due for another worker's scan.
		"record_due_scanner",
		// The waits' due scan is a loop like record_due's: a claim it leaves
		// rolls back, and a result it has not delivered stays resolved, for
		// another worker's scan.
		"wait_scanner",
		// The merge queue and the pipeline.yaml refresh are loops like the
		// relay (nil while pipeline.enabled is off): a batch or a read left
		// unfinished is taken up by the next worker.
		"merge_queue",
		"pipeline_config_refresh",
		// The check syncer is a loop like the relay; what it has not written
		// yet stays due in the database for another worker's.
		"workflow_check_syncer",
		// Stops before the client its wakes signal through and the
		// database it lists the chats from (orgpolicy.Watcher).
		"org_policy_watcher",
		"account_usage_poller",
		"write_ledger_prune",
		"ledger_retention",
		// Run retention (internal/retention): the run event log
		// and the run-start keys.
		"run_retention",
		// The machines' alerts (internal/machinemonitor): what a pass leaves,
		// the next worker's judges again.
		"machine_monitor",
		// The task claim sweep (internal/worksweep): a claim a pass does
		// not reach keeps its lease for the next worker's.
		"work_claim_sweep",
		// The deleted-project purge (internal/db/project_schedule.go).
		"project_purge",
		"project_app_deletions",
		// Who can open each app's project (internal/appaudience): what a pass
		// leaves stays due for the next worker's.
		"app_audiences",
		"account_recorder",
		"streaming_hub",
		"temporal_client",
		"chat_update_hub",
		"user_update_hub",
		"nats_conn",
		"debug_server",
		"db_pools",
		"probe_listener",
	}, plan.Stop())

	byName := map[string]bool{}
	for _, n := range plan {
		byName[n.Name] = true
		switch n.Name {
		case "temporal_worker":
			require.True(t, n.Run, "the Temporal worker polls")
			require.True(t, n.Drain, "the Temporal worker drains: that is what releases activities")
			require.True(t, n.Ready, "the Temporal worker gates readiness")
		case "workflow_event_relay", "trigger_delivery_relay", "wait_scanner", "org_policy_watcher", "account_usage_poller", "write_ledger_prune", "ledger_retention", "run_retention", "project_purge":
			require.True(t, n.Run, "%s runs", n.Name)
		case "account_recorder":
			require.True(t, n.Close, "the recorder flushes on close")
		}
	}
	require.True(t, byName["worker_daemon_router"], "the worker routes tools through its own router")
	require.True(t, byName["trigger_alerting"], "an automation an agent turns on is connected to its alerts by the worker")
}

// Readiness while the worker runs is what the hand-written /ready checked —
// the database, Temporal, NATS and the streaming hub — plus the Temporal
// worker polling, behind the drain gate.
func TestWorkerReadiness(t *testing.T) {
	var ready []string
	for _, n := range PlanWorker() {
		if n.Ready {
			ready = append(ready, n.Name)
		}
	}
	require.Equal(t, []string{"probe_listener", "db_pools", "nats_conn", "temporal_client", "streaming_hub", "temporal_worker"}, ready)
}

// The process-wide state is installed before anything could read it: the
// config-only settings before every other node, the database-backed globals
// (the LLM key provider, analytics, the error reporter) right after the
// database they read, its repository and its orm handle (analytics reads
// each consent through privacy, and the Reliant-key healer locks through
// locks, which are built first for it).
func TestWorkerInstallsProcessStateFirst(t *testing.T) {
	names := PlanWorker().Names()
	require.Equal(t, []string{"probe_listener", "integration_settings", "process_settings", "db_pools", "orm", "vault", "credentials_provideraccounts", "locks", "privacy", "process_runtime"}, names[:10])
}

// The worker's variants never reach another root: each is
// //forge:root-only worker (forge generate fails otherwise), and the gateway
// builds none of them.
func TestWorkerVariantsStayInTheWorker(t *testing.T) {
	gateway := PlanGateway().Names()
	for _, name := range []string{
		"worker_daemon_router", "worker_tools_factory", "worker_chat", "worker_run", "worker_trigger",
		"worker_catalog_search", "worker_integration_credentials", "remote_executor", "temporal_worker",
	} {
		require.Contains(t, PlanWorker().Names(), name)
		require.False(t, slices.Contains(gateway, name), "the gateway builds %s", name)
	}
}
