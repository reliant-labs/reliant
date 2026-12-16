// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// ReportNodeExecutionActivityName is the name the workflow dispatches the
// metering report by (runtime.reportNodeExecutionActivityName).
const ReportNodeExecutionActivityName = "ReportNodeExecution"

// ReportNodeExecutionInput is an alias, not a defined type: the workflow
// dispatches the report as a LOCAL activity (types/node_execution.go).
type ReportNodeExecutionInput = types.ReportNodeExecutionInput

// ReportNodeExecutionOutput is the report's answer.
type ReportNodeExecutionOutput = types.ReportNodeExecutionOutput

// EngineSwitch answers whether Reliant Engine is on for an org: whether its
// runs' node executions are metered. Decided once per run, when the run's
// root loads (LoadWorkflowActivity), so a replay never asks again. An error
// fails closed: the run is not metered.
//
// The worker wires the org's "engine" entitlement (internal/app's
// workerEngineSwitch); a deployment with no control plane wires
// DenyAllEngineSwitch.
type EngineSwitch interface {
	EngineEnabled(ctx context.Context, orgID string) (bool, error)
}

// DenyAllEngineSwitch is the switch with Engine off for every org.
func DenyAllEngineSwitch() EngineSwitch { return denyAllEngineSwitch{} }

type denyAllEngineSwitch struct{}

func (denyAllEngineSwitch) EngineEnabled(context.Context, string) (bool, error) { return false, nil }

// NodeExecutionOutcome is what the metering service did with one report.
type NodeExecutionOutcome string

const (
	NodeExecutionCharged           NodeExecutionOutcome = "CHARGED"
	NodeExecutionAlreadyReported   NodeExecutionOutcome = "ALREADY_REPORTED"
	NodeExecutionDrained           NodeExecutionOutcome = "DRAINED"
	NodeExecutionRateNotConfigured NodeExecutionOutcome = "RATE_NOT_CONFIGURED"
	// NodeExecutionUnknown: an answer this build does not know.
	NodeExecutionUnknown NodeExecutionOutcome = "UNKNOWN"
	// NodeExecutionSkipped: nothing to report to (no control plane, or one
	// without Engine metering). Never retried.
	NodeExecutionSkipped NodeExecutionOutcome = "SKIPPED"
	// NodeExecutionRefused: the metering service refused the report itself
	// (a 4xx). Never retried: the same report gets the same answer.
	NodeExecutionRefused NodeExecutionOutcome = "REFUSED"
)

// ErrNodeMeteringUnavailable is a NodeExecutionReporter with nowhere to
// report to (a self-hosted deployment, a control plane without Engine
// metering): the report is dropped, never retried.
var ErrNodeMeteringUnavailable = errors.New("engine node metering is not available")

// ErrNodeReportRefused wraps a refusal of the report itself (a 4xx): logged
// and dropped, never retried.
var ErrNodeReportRefused = errors.New("engine node execution report refused")

// NodeExecutionReporter sends one node execution to the metering service
// (control-plane's EngineMeteringInternalService, through the worker's
// adapter). Errors: ErrNodeMeteringUnavailable and ErrNodeReportRefused
// (wrapped) are final; anything else is transient and retried.
type NodeExecutionReporter interface {
	ReportNodeExecution(ctx context.Context, in ReportNodeExecutionInput) (NodeExecutionOutcome, int64, error)
}

// ReportNodeExecutionActivity reports one completed node of an Engine run for
// billing. The workflow schedules it as a local activity, once per completed
// node, only for a run whose org has Engine on (RunAttribution.EngineMetered),
// and never waits on it: a metering failure never fails or blocks a run.
//
// A transient failure is returned, so the activity's retry policy (bounded by
// its schedule-to-close) tries again with the SAME input: the idempotency key
// (run, node, attempt) is the workflow's, not this activity's attempt, so a
// retry can never charge twice. A final answer (no control plane, a refused
// report, RATE_NOT_CONFIGURED) is logged, counted and returned as success.
type ReportNodeExecutionActivity struct {
	reporter NodeExecutionReporter
}

// NewReportNodeExecutionActivity builds the activity; a nil reporter (a
// self-hosted worker) reports nothing.
func NewReportNodeExecutionActivity(reporter NodeExecutionReporter) *ReportNodeExecutionActivity {
	return &ReportNodeExecutionActivity{reporter: reporter}
}

// Name returns the activity name.
func (a *ReportNodeExecutionActivity) Name() string { return ReportNodeExecutionActivityName }

// Execute sends the report.
func (a *ReportNodeExecutionActivity) Execute(ctx context.Context, in ReportNodeExecutionInput) (ReportNodeExecutionOutput, error) {
	if a.reporter == nil {
		nodeReports().Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", string(NodeExecutionSkipped))))
		return ReportNodeExecutionOutput{Outcome: string(NodeExecutionSkipped)}, nil
	}
	outcome, charged, err := a.reporter.ReportNodeExecution(ctx, in)
	switch {
	case errors.Is(err, ErrNodeMeteringUnavailable):
		outcome = NodeExecutionSkipped
		logging.WarnContext(ctx, "Engine node execution not reported: no control plane meters Engine runs here",
			"org_id", in.OrgID, "run_id", in.RunID, "node_id", in.NodeID, "attempt", in.Attempt)
	case errors.Is(err, ErrNodeReportRefused):
		outcome = NodeExecutionRefused
		logging.ErrorContext(ctx, "Engine node execution report refused; the execution is not charged",
			"org_id", in.OrgID, "run_id", in.RunID, "node_id", in.NodeID, "attempt", in.Attempt, "error", err)
	case err != nil:
		// Transient: the retry policy sends the same report again.
		logging.WarnContext(ctx, "Engine node execution report failed; retrying",
			"org_id", in.OrgID, "run_id", in.RunID, "node_id", in.NodeID, "attempt", in.Attempt, "error", err)
		nodeReports().Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", "RETRY")))
		return ReportNodeExecutionOutput{}, err
	case outcome == NodeExecutionRateNotConfigured:
		// Admission keeps an org without a rate from starting an Engine
		// run, so this is a run admitted before its rate was cleared.
		logging.WarnContext(ctx, "Engine node execution not charged: the org has no Engine rate",
			"org_id", in.OrgID, "run_id", in.RunID, "node_id", in.NodeID, "attempt", in.Attempt)
	}
	nodeReports().Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", string(outcome))))
	return ReportNodeExecutionOutput{Outcome: string(outcome), ChargedUSDNanos: charged}, nil
}

var (
	nodeReportsOnce sync.Once
	nodeReportsCtr  metric.Int64Counter
)

// nodeReports counts Engine node execution reports by outcome (CHARGED,
// ALREADY_REPORTED, DRAINED, RATE_NOT_CONFIGURED, SKIPPED, REFUSED, UNKNOWN,
// and RETRY for an attempt that failed transiently).
func nodeReports() metric.Int64Counter {
	nodeReportsOnce.Do(func() {
		var err error
		nodeReportsCtr, err = otel.GetMeterProvider().Meter("github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers").
			Int64Counter("reliant.engine.node_execution_reports",
				metric.WithUnit("{report}"),
				metric.WithDescription("Engine node execution reports sent to the metering service, by outcome."))
		if err != nil {
			otel.Handle(err)
		}
	})
	return nodeReportsCtr
}
