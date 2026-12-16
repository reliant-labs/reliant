// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"strings"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	types "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// A run's billing identity and, for an Engine run, its node metering.
//
// Every run carries a RunAttribution (types.RunAttribution): the org it bills
// to, the root run's id, and the Engine end user and app it is for. The
// workflow decides it once, from the root definition load's recorded result
// (LoadedWorkflow), so a replay reads the same answer the first execution
// did; every activity of the run, a spawned sub-agent's included, carries the
// ROOT's in RuntimeContext.Attribution.
//
// A run whose org has Reliant Engine on (RunAttribution.EngineMetered, the
// Engine switch's answer at that load) reports each node it completes to the
// metering service, once: an activity node when its activity succeeds, an
// approval when it resolves (the wait for a person is never charged), a
// sub-workflow node when it returns. Interpreter-only nodes (loop, router,
// join) are not reported, and neither is a node that failed, was cancelled or
// whose failure was tolerated. A run that is not metered schedules nothing:
// no version marker, no local activity, so its history is what it was.
//
// # The idempotency key
//
// Each report is keyed (run_id, node_id, attempt), and control-plane charges a
// key once:
//
//   - run_id is the root run's workflows row id (its Temporal workflow id).
//   - node_id is the node's position: the root execution chain's run id
//     (rootRunIDFrom: a chat runs every message under one workflow id, and
//     each message is a run of its own), the sub-agent's workflow id when the
//     node is a spawned agent's, the dotted node path, and the iteration of
//     every loop around it (ExecutionContext.LoopPath).
//   - attempt is the run's ordinal of executions of that node position, loop
//     iterations aside (a loop's tenth turn is attempt 10; a router or goto
//     re-run increments it too): 1 the first time. It is counted in workflow
//     code, so a replay counts the same, and it is never Temporal's activity
//     attempt: a retry of the report sends the same key.
//
// The counts ride the root's ExecutionContext (NodeExecutions) across
// continue-as-new, keyed without the loop iteration so their number is bounded
// by the graph, not by how long the run lives. A restart of an interrupted run
// from its checkpoint that does not carry them starts counting from 1 again;
// a key it repeats is ALREADY_REPORTED, so the worst case is an execution not
// charged, never one charged twice.
//
<<<<<<< HEAD
// # Never in the run's way
//
// The report is a local activity (one marker event) the workflow does not
// wait on: it runs in a coroutine of its own, on a disconnected context, so a
// cancelled run still reports the nodes it completed. A failure is retried
// within reportNodeExecutionOptions' schedule-to-close and then logged; it
// never fails, pauses or blocks the run.
=======
// # Draining at execution closure
//
// Reports run concurrently on disconnected contexts so cancellation does not
// discard completed nodes. Before returning (including continue-as-new), the
// root drains outstanding reports through their bounded retry policy. Exhausted
// reports are logged, not propagated as node failures.
>>>>>>> refs/remotes/origin/main

// nodeMeteringChangeID gates the report a metered run schedules. Only a
// metered run asks (no history recorded before metering existed has one), so
// the version marker never appears in a run that is not metered.
const nodeMeteringChangeID = "engine-node-metering"

// reportNodeExecutionActivityName is handlers.ReportNodeExecutionActivityName,
// spelled here because the runtime does not import handlers
// (TestReportNodeExecutionNameMatchesTheWorkflow holds the two equal).
const reportNodeExecutionActivityName = "ReportNodeExecution"

// ReportNodeExecutionActivityName is the name the workflow dispatches the
// metering report by, for the registration test in activities.
const ReportNodeExecutionActivityName = reportNodeExecutionActivityName

// reportNodeExecutionOptions bound a report: short attempts, because a local
// activity holds the workflow task open while it runs, retried for at most
// two minutes. A report still failing then is logged and dropped.
var reportNodeExecutionOptions = workflow.LocalActivityOptions{
	StartToCloseTimeout:    5 * time.Second,
	ScheduleToCloseTimeout: 2 * time.Minute,
	RetryPolicy: &temporal.RetryPolicy{
		InitialInterval:    time.Second,
		BackoffCoefficient: 2.0,
		MaximumInterval:    30 * time.Second,
	},
}

// runAttributionKey holds the run's *types.RunAttribution in the workflow
// context (startRunAttribution).
type runAttributionKey struct{}

// nodeMeteringKey holds the metered run's *nodeExecutionLedger.
type nodeMeteringKey struct{}

// nodeExecutionLedger counts a metered run's node executions by position.
// Its map is the root ExecutionContext's NodeExecutions, so continue-as-new
// carries it.
type nodeExecutionLedger struct {
<<<<<<< HEAD
	counts map[string]int
=======
	counts  map[string]int
	pending int
}

// drainNodeExecutionReports must run before every root execution return, not
// just successful completion: cancellation and continue-as-new close it too.
func drainNodeExecutionReports(ctx workflow.Context) {
	ledger, _ := ctx.Value(nodeMeteringKey{}).(*nodeExecutionLedger)
	if ledger == nil || ledger.pending == 0 {
		return
	}
	if workflow.GetVersion(ctx, "engine-node-metering-drain", workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return
	}
	dctx, _ := workflow.NewDisconnectedContext(ctx)
	_ = workflow.Await(dctx, func() bool { return ledger.pending == 0 })
>>>>>>> refs/remotes/origin/main
}

// next is the ordinal of this execution of the node at position: 1 the first
// time the run executes it.
func (l *nodeExecutionLedger) next(position string) int {
	l.counts[position]++
	return l.counts[position]
}

// startRunAttribution decides the run's attribution from its root load and
// keeps it in the returned context for every activity the run schedules; for
// a metered run it also starts the node ledger on execCtx, the root's.
// Deterministic: it reads only the recorded load result and workflow info, and
// issues no command. A run with no org is not attributed (its calls are
// charged unattributed, as before attribution existed).
func startRunAttribution(ctx workflow.Context, loaded *LoadedWorkflow, execCtx *ExecutionContext) workflow.Context {
	if loaded == nil || loaded.OrgID == "" {
		return ctx
	}
	attr := &types.RunAttribution{
		OrgID:         loaded.OrgID,
		RunID:         workflow.GetInfo(ctx).WorkflowExecution.ID,
		EndUserID:     loaded.EndUserID,
		EngineAppID:   loaded.EngineAppID,
		EngineMetered: loaded.EngineMetered,
	}
	ctx = workflow.WithValue(ctx, runAttributionKey{}, attr)
	if !attr.EngineMetered || execCtx == nil {
		return ctx
	}
	if execCtx.NodeExecutions == nil {
		execCtx.NodeExecutions = make(map[string]int)
	}
	return workflow.WithValue(ctx, nodeMeteringKey{}, &nodeExecutionLedger{counts: execCtx.NodeExecutions})
}

// runAttributionFrom is a copy of the run's attribution for an activity's
// RuntimeContext, nil in a context startRunAttribution did not set up (a run
// with no org, a test that builds no run).
func runAttributionFrom(ctx workflow.Context) *types.RunAttribution {
	if ctx == nil {
		return nil
	}
	attr, _ := ctx.Value(runAttributionKey{}).(*types.RunAttribution)
	if attr == nil {
		return nil
	}
	cp := *attr
	return &cp
}

// reportNodeExecution reports one completed execution of the node at nodePath
// (its dotted path in the graph) of type nodeType, run in scope, when the run
// is metered; otherwise it does nothing at all. It never blocks: the report
// runs in a coroutine of its own (see the file comment).
func reportNodeExecution(ctx workflow.Context, scope *ExecutionContext, nodePath, nodeType string) {
	if ctx == nil || nodePath == "" {
		return
	}
	attr, _ := ctx.Value(runAttributionKey{}).(*types.RunAttribution)
	ledger, _ := ctx.Value(nodeMeteringKey{}).(*nodeExecutionLedger)
	if attr == nil || !attr.EngineMetered || ledger == nil {
		return
	}
	if workflow.GetVersion(ctx, nodeMeteringChangeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return
	}
	position, loopPath, workflowRef := nodePath, "", ""
	if scope != nil {
		// A spawned sub-agent runs under a workflow id of its own, and its
		// graph's node paths are the same as any other agent's.
		if scope.WorkflowID != "" && scope.WorkflowID != attr.RunID {
			position = scope.WorkflowID + "/" + nodePath
		}
		loopPath = scope.LoopPath
		if scope.Telemetry != nil {
			workflowRef = scope.Telemetry.WorkflowRef
		}
	}
	input := types.ReportNodeExecutionInput{
		OrgID:       attr.OrgID,
		RunID:       attr.RunID,
		NodeID:      meteredNodeID(rootRunIDFrom(ctx), position, loopPath),
		Attempt:     ledger.next(position),
		NodeType:    nodeType,
		WorkflowRef: workflowRef,
		EndUserID:   attr.EndUserID,
		EngineAppID: attr.EngineAppID,
		ExecutedAt:  workflow.Now(ctx).UTC(),
	}
<<<<<<< HEAD
	workflow.Go(ctx, func(gctx workflow.Context) {
=======
	// Count before scheduling: the root can return before this coroutine runs.
	ledger.pending++
	workflow.Go(ctx, func(gctx workflow.Context) {
		defer func() { ledger.pending-- }()
>>>>>>> refs/remotes/origin/main
		// A cancelled run still reports what it completed.
		reportCtx, _ := workflow.NewDisconnectedContext(gctx)
		reportCtx = workflow.WithLocalActivityOptions(reportCtx, reportNodeExecutionOptions)
		var out types.ReportNodeExecutionOutput
		if err := workflow.ExecuteLocalActivity(reportCtx, reportNodeExecutionActivityName, input).Get(reportCtx, &out); err != nil {
			workflow.GetLogger(gctx).Warn("[Workflow Runtime] Engine node execution report failed; the execution is not charged",
				"runID", input.RunID, "nodeID", input.NodeID, "attempt", input.Attempt, "error", err)
		}
	})
}

// meteredNodeID is a node execution's node_id: the root execution chain's
// run id, the node's position (sub-agent and node path) and, inside loops,
// the iteration of each: "<run>/<position>@<loop>#<i>/<loop>#<j>".
func meteredNodeID(rootRunID, position, loopPath string) string {
	var b strings.Builder
	if rootRunID != "" {
		b.WriteString(rootRunID)
		b.WriteByte('/')
	}
	b.WriteString(position)
	if loopPath != "" {
		b.WriteByte('@')
		b.WriteString(loopPath)
	}
	return b.String()
}
