// Copyright (c) 2026 Reliant Labs
package telemetry

import "strings"

// How a workflow run ended, for whoever judges a release: the run counter
// (MetricWorkflowRuns) and the status of the span of the WorkflowStatus
// activity that records a run's terminal status. A run that fails at the
// application level (a node's expression errors, a provider gives up) ends in
// activities that all succeed, so without these neither a span's error status
// nor any metric says that runs are failing. Like ai_attrs.go's, they are a
// public contract once released: never rename one in place, add the new name
// beside it.

// MetricWorkflowRuns counts workflow runs at their terminal status, once per
// run, by AttrWorkflowRunWorkflow, AttrWorkflowRunOutcome and
// AttrWorkflowRunChild.
const MetricWorkflowRuns = "reliant.workflow.runs"

// MetricWorkflowRunDuration is how long a root run took, in seconds, from
// its start (across continue-as-new) to its terminal status, by
// AttrWorkflowRunWorkflow and AttrWorkflowRunOutcome. Recorded beside
// MetricWorkflowRuns, under its series cap; a run another run started is not
// recorded, nor one whose status does not carry its start (a workflow that
// predates it). Wall time: a run paused or waiting on a person or a machine
// is still running. The wait before a triggered run started is
// MetricTriggerQueueWait.
const MetricWorkflowRunDuration = "reliant.workflow.run.duration"

// The attributes of MetricWorkflowRuns. Never an org, user, chat or run id.
const (
	// AttrWorkflowRunWorkflow is the workflow's name (WorkflowDisplayName):
	// "agent" for builtin://agent, a project workflow's file name. A name
	// past the metric's series cap is ObserveMetricOther.
	AttrWorkflowRunWorkflow = "workflow"
	// AttrWorkflowRunOutcome is a WorkflowRun* value.
	AttrWorkflowRunOutcome = "outcome"
	// AttrWorkflowRunChild reports a run another run started (a spawned
	// sub-agent, a node of a parent graph); a run is counted once by
	// child=false.
	AttrWorkflowRunChild = "child"
)

// Values of AttrWorkflowRunOutcome and AttrWorkflowRunStatus: the run's
// lifecycle status as it ended. A run that completed into a declared failure
// outcome (a node's `outcome: failure`) is WorkflowRunCompleted: its graph
// ran to the end and decided the verdict itself.
const (
	WorkflowRunCompleted = "completed"
	WorkflowRunFailed    = "failed"
	// WorkflowRunCancelled: someone stopped the run, or its user went on
	// without its machine. Not a failure.
	WorkflowRunCancelled = "cancelled"
)

// The attributes the WorkflowStatus activity's span carries for a terminal
// status. A failed run's span also carries AttrErrorType (a
// WorkflowRunFailure* value or ErrorTypeError) and, unless the failure is
// WorkflowRunFailurePolicyRefused, an error status.
const (
	// AttrWorkflowRunName is the run's workflow (WorkflowDisplayName).
	AttrWorkflowRunName = "reliant.workflow.run.name"
	// AttrWorkflowRunStatus is how the run ended: a WorkflowRun* value.
	AttrWorkflowRunStatus = "reliant.workflow.run.status"
)

// WorkflowRunFailurePolicyRefused is the error.type of a run an org policy
// refused: the org's own rule working, so its span's status is left alone.
const WorkflowRunFailurePolicyRefused = "policy_refused"

// WorkflowDisplayName is a workflow reference as the name a dashboard groups
// by: "builtin://agent" and "agent" are both "agent", a project workflow's
// path is its file's name without the extension.
func WorkflowDisplayName(ref string) string {
	name := ref
	if i := strings.Index(name, "://"); i >= 0 {
		name = name[i+3:]
	}
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	name = strings.TrimSuffix(strings.TrimSuffix(name, ".yaml"), ".yml")
	if name == "" {
		return ref
	}
	return name
}
