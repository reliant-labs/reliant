// Copyright (c) 2025 Reliant Labs
package workersetup

import "github.com/reliant-labs/reliant/internal/store"

// dispatchTriggerReads is what the workflow-event dispatcher reads: the event
// owner's triggers, the launch event of a run and its chat's row.
type dispatchTriggerReads struct {
	store.TriggerExtStore
	store.TriggerEventExtStore
	store.ChatExtStore
}
