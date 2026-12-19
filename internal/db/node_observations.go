package db

import "github.com/reliant-labs/reliant/internal/db/core"

// NodeObservation is an alias to the shared core node-observation model.
type NodeObservation = core.NodeObservation

// NodeObservationWrite is an alias to how an InsertNodeObservation ended.
type NodeObservationWrite = core.NodeObservationWrite

// The node observation constants, re-exported for the Repo's callers.
const (
	NodeObservationSourceWorkflow = core.NodeObservationSourceWorkflow
	NodeObservationSourceModel    = core.NodeObservationSourceModel
	// NodeObservationSourceReconciler is the reconciler's own record.
	NodeObservationSourceReconciler = core.NodeObservationSourceReconciler
	NodeObservationStored           = core.NodeObservationStored
	NodeObservationDuplicate        = core.NodeObservationDuplicate
	NodeObservationCapped           = core.NodeObservationCapped
)
