// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/reliant-labs/reliant/internal/orgpolicy"
	"github.com/reliant-labs/reliant/internal/telemetry"
	wfobserve "github.com/reliant-labs/reliant/internal/workflow/observe"
)

// recordRunEnd reports a terminal status to monitoring: it counts the run by
// how it ended (telemetry.MetricWorkflowRuns), records how long a root run
// took (telemetry.MetricWorkflowRunDuration, from input.RunStartedAtMs), and,
// for a failed run, sets an error status on this activity's span
// (RunActivity:WorkflowStatus).
//
// A run that fails at the application level — a node's expression errors, a
// provider gives up — ends with every activity it ran succeeding and no RPC
// erring: the workflow records "failed" here and returns nil. A release that
// made every run of a workflow fail (v1.38.0-rc.6's `pr` runs) was therefore
// invisible to release health, which reads span error status and alerts. This
// span is the run's terminal transition, one per run, and it fails for no
// other reason a run's health would hide, so its error ratio is the failed
// share of status writes.
//
// A cancelled run is not a failure, nor is one an org policy refused: that is
// the org's own rule working, so its span says error.type=policy_refused and
// keeps its status. The error's text is never recorded: it can carry anything
// a node or provider put in it, and the full text is in the run's diagnostics
// and the logs.
func (a *WorkflowStatusActivity) recordRunEnd(ctx context.Context, input WorkflowStatusInput) {
	var outcome string
	switch input.Status {
	case "completed":
		outcome = telemetry.WorkflowRunCompleted
	case "failed":
		outcome = telemetry.WorkflowRunFailed
	case "cancelled":
		outcome = telemetry.WorkflowRunCancelled
	default:
		return
	}
	name := telemetry.WorkflowDisplayName(input.WorkflowName)
	recorder := a.runMetrics
	if recorder == nil {
		recorder = wfobserve.DefaultRecorder()
	}
	recorder.CountRun(ctx, wfobserve.RunEnd{Workflow: name, Outcome: outcome, Child: isChildRun(input), Duration: runDuration(input, time.Now())})

	span := trace.SpanFromContext(ctx)
	span.SetAttributes(
		attribute.String(telemetry.AttrWorkflowRunName, name),
		attribute.String(telemetry.AttrWorkflowRunStatus, outcome),
	)
	if outcome != telemetry.WorkflowRunFailed {
		return
	}
	class := runFailureClass(input)
	span.SetAttributes(attribute.String(telemetry.AttrErrorType, class))
	if class == telemetry.WorkflowRunFailurePolicyRefused {
		return
	}
	reason := "workflow run failed: " + class
	span.RecordError(errors.New(reason))
	span.SetStatus(codes.Error, reason)
}

// runDuration is how long a run took up to now, from its start; zero when its
// status does not carry the start.
func runDuration(input WorkflowStatusInput, now time.Time) time.Duration {
	if input.RunStartedAtMs <= 0 {
		return 0
	}
	return now.Sub(time.UnixMilli(input.RunStartedAtMs))
}

// runFailureClass is a failed run's error.type: WorkflowRunFailurePolicyRefused
// for a run an org policy refused, ErrorTypeError for any other.
func runFailureClass(input WorkflowStatusInput) string {
	if _, ok := orgpolicy.RefusalOf(errors.New(input.Error)); ok {
		return telemetry.WorkflowRunFailurePolicyRefused
	}
	return telemetry.ErrorTypeError
}
