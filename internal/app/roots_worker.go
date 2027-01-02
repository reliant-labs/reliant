// Copyright (c) 2025 Reliant Labs

package app

import (
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/accountlimits"
	"github.com/reliant-labs/reliant/internal/triggers/recorddue"
	"github.com/reliant-labs/reliant/internal/triggers/workflowevent"
	waitscanner "github.com/reliant-labs/reliant/internal/waits/scanner"
	webhookdelivery "github.com/reliant-labs/reliant/internal/webhookout/delivery"
	"github.com/reliant-labs/reliant/internal/workersetup"
	"github.com/reliant-labs/reliant/internal/workflowcheck"
)

// The worker root's field order is its STOP order: the first field stops
// first, and a field's closure is built just before it. That order is
// load-bearing (TestWorkerStopsTakingWorkFirst):
//
//  1. temporal_worker: stops taking work first. Its Drain stops polling,
//     gives in-flight activities a short grace, then cancels the ones still
//     running and waits for them to report — releasing them, so Temporal
//     re-dispatches them to a live replica rather than waiting out their
//     heartbeat timeout (workersetup.Worker). It is also the node whose
//     Ready ("polling") holds the process's readiness until it polls.
//  2. workflow_event_relay, trigger_delivery_relay, record_due_scanner, wait_scanner, merge_queue,
//     pipeline_config_refresh, workflow_check_syncer, account_usage_poller,
//     write_ledger_prune, ledger_retention, run_retention, machine_monitor, project_purge: the background
//     loops, which take no Temporal tasks; each ends with its context.
//  3. account_recorder: after every loop, because the activities record into
//     it; its Close flushes the rate-limit state they recorded. It is a
//     field of its own for that: reached only through the Temporal worker,
//     it would be built just before it and stop right after it, ahead of
//     the loops.
//
// Then the infrastructure, each after everything that uses it — the
// streaming hub, the Temporal client, the update hubs and NATS, the
// diagnostics listener, the database — which is why each is a field too:
// reached first through the Temporal worker or a loop, it would stop between
// them. The probe listener (HEALTH_PORT) answers for the whole of boot and
// drain: the readiness paths say "draining" from the first moment of the
// stop.
//
// The last fields are the process-wide state, so they are built FIRST:
// Settings (config only) before any other node, Runtime (the database-backed
// globals) right after the database.
//
// The worker never migrates: the api-server owns the schema, and the
// database provider waits for it (migrate=wait).

// Worker's doc comment is `reliant server worker`'s help (roots_gen.go): the
// first paragraph its Short, the rest its Long.

// Run the Temporal workflow worker
//
// Starts a Temporal worker that processes workflow executions. Connects to
// an external Temporal server and executes workflow activities (LLM inference,
// tool execution routing, etc.).
//
// Designed to run as N replicas for horizontal scaling.
//
//forge:root worker command=server,worker migrate=wait
type Worker struct {
	TemporalWorker *workersetup.Worker
	Relay          *workflowevent.Relay
	// WebhookRelay fans run events out to their org's webhook endpoints
	// (internal/webhookout/delivery), a background loop like Relay.
	WebhookRelay      *webhookdelivery.Relay
	TriggerDeliveries *TriggerDeliveryRelay
	// RecordDue fires record_due triggers from the due scan; nil while
	// pipeline.enabled is off.
	RecordDue recorddue.Service
	// Waits checks open waits (wait_for) and delivers the results of the
	// decided ones into their chats (internal/waits/scanner), a background
	// loop like Relay.
	Waits waitscanner.Service
	// MergeQueue drives the Reliant merge queue of every enrolled
	// repository this worker leads (internal/mergequeue), its code
	// operations as jobs on the gate pool's daemons; nil, and nothing runs,
	// while pipeline.enabled is off. A background loop like Relay: a batch
	// it leaves mid-round is abandoned and requeued by the next leader.
	MergeQueue *MergeQueue
	// ConfigRefresh reads the pipeline.yaml base-branch pushes leave
	// pending, on the gate pool's daemons; nil while pipeline.enabled is
	// off. A loop like Relay: a read it leaves stays due for another.
	ConfigRefresh *PipelineConfigRefresh
	// Checks writes the GitHub check runs workflows' `check:` blocks
	// declare (workflowcheck), a background loop like Relay.
	Checks *workflowcheck.Syncer
	// PolicyWatcher wakes the chats an org policy paused once the org's
	// policy changes (orgpolicy.Watcher); nil with no policies.
	PolicyWatcher *OrgPolicyWatcher
	UsagePoller   *accountlimits.Poller
	LedgerPrune   *WriteLedgerPrune
	Retention     *LedgerRetention
	// RunRetention deletes finished runs' event logs and expired run-start
	// idempotency keys (internal/retention).
	RunRetention *RunRetention
	// MachineMonitor judges the machines' alerts from what their daemons
	// report (internal/machinemonitor).
	MachineMonitor *MachineMonitor
	// WorkClaimSweep keeps the claims runs hold on tasks in step with the
	// runs (internal/worksweep).
	WorkClaimSweep *WorkClaimSweep
	// ChatHolds puts chats on hold and pauses what they run
	// (internal/holdsweep).
	ChatHolds *ChatHolds
	// ProjectPurge purges deleted projects once their restore window ends.
	ProjectPurge *ProjectPurge
	// ProjectAppDeletions retries the hosted-app deletions of deleted
	// projects the control plane did not answer.
	ProjectAppDeletions *ProjectAppDeletions
	Recorder            *AccountRecorder
	Streaming           *StreamingHub
	Temporal            *TemporalClient
	// Updates publishes the user and chat updates the services commit; it
	// has no lifecycle, and orders the hubs after the Temporal client. NATS
	// starts before the client, which publishes stop nudges on it
	// (stopnudge).
	Updates core.UpdatePublisher
	// Debug is off with PPROF_PORT=0; it stops after NATS, so a profile can
	// be taken through the drain.
	Debug    *DebugServer
	Runtime  *ProcessRuntime
	Settings *ProcessSettings
}
