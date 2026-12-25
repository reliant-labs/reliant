// Copyright (c) 2025 Reliant Labs
package types

import "time"

// ReportNodeExecution is dispatched as a LOCAL activity (runtime
// node_metering.go), so its input lives here for the reason mailbox.go
// gives: a local activity's argument is handed to the registered function by
// reflection, and must already be its parameter type. handlers re-exports it
// as an alias.
//
// The field names deliberately avoid step_id, workflow_id and chat_id: the
// activity wrapper reads those to write a step_executions row and a node
// event, and a billing report is neither.

// ReportNodeExecutionInput is one execution of an Engine run's node, as
// control-plane's EngineMeteringInternalService.ReportNodeExecution takes it.
// (RunID, NodeID, Attempt) is the idempotency key: every retry of the activity
// carries the same three, so control-plane charges the execution once.
type ReportNodeExecutionInput struct {
	// OrgID is the org the run bills to (RunAttribution.OrgID).
	OrgID string `json:"org_id"`
	// RunID is the root run's workflows row id (RunAttribution.RunID).
	RunID string `json:"run_id"`
	// NodeID names the node's position in the run: which execution of the
	// root workflow, which sub-agent, its dotted node path and the iteration
	// of every loop around it (runtime.meteredNodeID).
	NodeID string `json:"node_id"`
	// Attempt is the workflow-side ordinal of this node's execution in the
	// run, from 1: a loop iteration or a router/goto re-run increments it.
	// Never Temporal's activity attempt.
	Attempt int `json:"attempt"`
	// NodeType and WorkflowRef are informational (control-plane records them
	// in the charge's metadata).
	NodeType    string `json:"node_type,omitempty"`
	WorkflowRef string `json:"workflow_ref,omitempty"`
	// EndUserID and EngineAppID are the run's (RunAttribution); optional.
	EndUserID   string `json:"end_user_id,omitempty"`
	EngineAppID string `json:"engine_app_id,omitempty"`
	// ExecutedAt is when the node completed, in workflow time.
	ExecutedAt time.Time `json:"executed_at"`
}

// ReportNodeExecutionOutput is what control-plane answered.
type ReportNodeExecutionOutput struct {
	// Outcome is CHARGED, ALREADY_REPORTED, DRAINED, RATE_NOT_CONFIGURED,
	// or SKIPPED when this deployment has no control plane to report to.
	Outcome         string `json:"outcome"`
	ChargedUSDNanos int64  `json:"charged_usd_nanos,omitempty"`
}
