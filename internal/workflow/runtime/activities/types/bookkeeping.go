// Copyright (c) 2025 Reliant Labs
package types

// The run's bookkeeping activities — ActivityLoadWorkflow, LoadPresetParams
// and WorkflowCheckpoint — are dispatched as LOCAL activities
// (runtime.executeBookkeeping), so their inputs live here for the reason
// mailbox.go gives: a local activity's argument is handed to the registered
// function by reflection, and must already be its parameter type. handlers
// re-exports each as an alias.

// WorkflowSourceStaleErrType is the Temporal error type of a "started" status
// the run's workflow source could not be recorded on, while its row may still
// hold a closure digest of other definitions. The run must not go on: the
// digest on its row is what a grant was approved against.
const WorkflowSourceStaleErrType = "WorkflowSourceDigestStale"

// WorkflowStatusAfterSourceErrType is the Temporal error type of a "started"
// status that failed after the run's workflow source was recorded on its row
// (or with nothing to record). It is retried like any status write, but it
// says nothing about the digest on the row, so the run is never ended for it.
const WorkflowStatusAfterSourceErrType = "WorkflowStatusAfterSource"

// Where the chat of an end user's run got the inputs its runs are built from
// (LoadWorkflowOutput.EndUserInputs).
const (
	// EndUserInputsFromApp: the app's own start.
	EndUserInputsFromApp = "app"
	// EndUserInputsFromElsewhere: a step of another run, or an automation.
	EndUserInputsFromElsewhere = "other"
)

// LoadWorkflowInput contains the input for loading a workflow
type LoadWorkflowInput struct {
	ChatID       string `json:"chat_id" reliant:"-"` // Chat ID to resolve project path
	WorkflowName string `json:"workflow_name"`       // Workflow name or path
	// CatalogPin is the project catalog the run started with (the root
	// load's LoadWorkflowOutput.CatalogPin): every later load of the run (a
	// child, a loop body, a router target) reads its project workflows and
	// presets from it, so one run executes one definition tree. Empty pins
	// the catalog as it is now: a root load, or a run recorded before pins.
	CatalogPin string `json:"catalog_pin,omitempty" reliant:"-"`
	// Root marks a run's root load, which also describes where the run's
	// definitions come from (LoadWorkflowOutput.WorkflowSource) for the run
	// to record. False for every other load (a child, a loop body, a router
	// target), and from a workflow that predates it.
	Root bool `json:"root,omitempty" reliant:"-"`
	// WorkflowID is the run this load is for, on every load after the root's
	// (a ref child, a loop body, a router target). A project definition such a
	// load picks over a same-named account workflow is recorded on the run
	// before any of its steps can resolve a secret.
	WorkflowID string `json:"workflow_id,omitempty" reliant:"-"`
}

// LoadPresetParamsInput is the input for loading preset params
type LoadPresetParamsInput struct {
	ProjectPath string `json:"project_path"`
	ProjectID   string `json:"project_id"`
	// ChatID is the run's chat: its project, and the machine it runs on,
	// whose synced presets a project preset is read from. It wins over
	// ProjectID.
	ChatID     string `json:"chat_id" reliant:"-"`
	PresetName string `json:"preset_name"`
	// CatalogPin is the project catalog the run started with
	// (LoadWorkflowInput.CatalogPin): a project preset is read from it.
	CatalogPin string `json:"catalog_pin,omitempty" reliant:"-"`
}

// WorkflowCheckpointInput is the input for the WorkflowCheckpoint activity.
// It records the position a workflow run has reached: the top-level node it
// just entered and, for loop nodes, the loop iteration in flight. This is the
// position truth used by SendMessage to resume an interrupted
// (failed/terminated) run at position instead of restarting at graph entry.
type WorkflowCheckpointInput struct {
	ChatID        string `json:"chat_id" reliant:"-"`
	WorkflowID    string `json:"workflow_id"`
	NodeID        string `json:"node_id"`
	LoopIteration int64  `json:"loop_iteration,omitempty"`
	// CatalogPin is the catalog the run started with, recorded beside its
	// position so a restart from here loads the same definitions.
	CatalogPin string `json:"catalog_pin,omitempty"`
	// RunID is the run's AI-monitoring id (forge.ai.run.id), recorded beside
	// its position so a restart from here continues the same run.
	RunID string `json:"run_id,omitempty"`
}
