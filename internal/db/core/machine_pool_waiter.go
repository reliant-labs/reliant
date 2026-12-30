package core

import "time"

// PriorityAgingInterval raises a waiting run's effective priority by one for
// each interval it has waited, so a stream of newer, higher-priority arrivals
// cannot starve it: after W of waiting it is ahead of every newer arrival below
// priority + W/PriorityAgingInterval. A machine pool's queue
// (machinepool.EffectivePriority) and a workflow's own
// (store.capacityAdmissionOrderOf, up to concurrency.max_aged_priority) age by
// the same step.
const PriorityAgingInterval = 15 * time.Minute

// MachinePoolWaiter is one run waiting for a slot on a machine pool: a row of
// machine_pool_waiters (dev-docs/design/machine-pools.md, "Priority and
// reserved slots"). Exactly one of TriggerEventID (a trigger firing) and
// WorkflowID (a workflow's `daemon: {pool: …}`) is set.
type MachinePoolWaiter struct {
	MachinePoolID string
	// Key is the waiter's identity in its pool: "event:<trigger_event_id>"
	// or "run:<workflow_id>/<scope>".
	Key       string
	UserID    string
	ProjectID string
	// TriggerEventID is the firing waiting (path A).
	TriggerEventID string
	// WorkflowID and Scope are the run placement waiting (path B).
	WorkflowID string
	Scope      string
	// Priority is the declared placement priority, resolved once.
	Priority int
	// Disk is the disk the run asks of a member, as it last asked.
	Disk PlacementDisk
	// Seq orders waiters of equal priority (FIFO), fixed at first enrollment.
	Seq int64
	// EnqueuedAt is when it first enrolled; aging counts from it.
	EnqueuedAt time.Time
	// LastSeenAt is when it last asked for a slot.
	LastSeenAt time.Time

	// Read with the waiter, never written: the firing's identity (to fire it
	// again), its trigger, the workflow's name and the run's chat.
	EventKind TriggerEventKind
	DedupeKey string
	TriggerID string
	Workflow  string
	ChatID    string
}
