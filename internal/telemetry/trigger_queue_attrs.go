// Copyright (c) 2026 Reliant Labs
package telemetry

// MetricTriggerQueueWait is how long a trigger's firing waited before its run
// launched, in seconds: from its stored event's created_at (the firing's
// first attempt) to the launch that succeeded. A firing that waits for a
// member of its machine pool, or for its workflow's concurrency cap, is
// redriven until one launches it, and each attempt is a trigger.fire span of
// its own, so no span holds the whole wait; this does. A firing with no
// stored event yet waited only its own attempt. Recorded for every launch,
// with or without a pool, by AttrWorkflowRunWorkflow, AttrTriggerQueuePool,
// AttrTriggerQueueKind and AttrTriggerQueueResumed. How long the run then
// took is MetricWorkflowRunDuration.
//
// Like the other metric names here, a public contract once released: never
// rename one in place, add the new name beside it.
const MetricTriggerQueueWait = "reliant.trigger.queue_wait"

// The attributes of MetricTriggerQueueWait, beside AttrWorkflowRunWorkflow
// (the trigger's workflow, WorkflowDisplayName). Never an org, user, trigger,
// event, chat, run or machine id, and never a machine's name. A set new past
// the metric's series cap is recorded with workflow and pool
// ObserveMetricOther.
const (
	// AttrTriggerQueuePool is the name of the machine pool the run was
	// placed on, "" for a trigger bound to no pool.
	AttrTriggerQueuePool = "pool"
	// AttrTriggerQueueKind is the trigger's kind (schedule, webhook,
	// integration, workflow_event, record_due).
	AttrTriggerQueueKind = "trigger_kind"
	// AttrTriggerQueueResumed marks a launch that continued an event already
	// launched (its chat committed, its start possibly not): its wait counts
	// from the same event, so it is kept apart from a first launch's.
	AttrTriggerQueueResumed = "resumed"
)
