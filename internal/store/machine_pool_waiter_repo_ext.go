package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// A machine pool's waiting queue (internal/machinepool queue.go;
// dev-docs/design/machine-pools.md, "Priority and reserved slots"): one row
// per run waiting for a slot. machinepool orders the queue and decides who
// may take a slot; these are its reads and writes.

// MachinePoolWaiterExtra holds no computed fields; it exists for the
// generated struct's embed.
type MachinePoolWaiterExtra struct{}

// liveEventWaiterSQL is true for an event waiter (alias w) whose firing still
// waits for this pool: the event is pending and its trigger still places on
// the pool. A firing that launched, settled, or whose trigger was moved to
// another machine or pool holds no place, whatever its row says.
const liveEventWaiterSQL = `EXISTS (
    SELECT 1 FROM trigger_events we JOIN triggers wt ON wt.id = we.trigger_id
    WHERE we.id = w.trigger_event_id AND we.outcome = 'pending' AND wt.machine_pool_id = w.machine_pool_id)`

// liveRunWaiterSQL is true for a run waiter (alias w) whose run is live (the
// states livePlacementSQL counts) and not yet placed at its scope.
const liveRunWaiterSQL = `(EXISTS (
    SELECT 1 FROM workflows ww WHERE ww.id = w.workflow_id
    AND (ww.state IN (1, 2) OR (ww.state = 3 AND ww.stop_reason = 3)))
  AND NOT EXISTS (
    SELECT 1 FROM run_machine_placements wp WHERE wp.workflow_id = w.workflow_id AND wp.scope = w.scope))`

// liveWaiterSQL is true for a waiter (alias w) that still waits.
const liveWaiterSQL = `((w.trigger_event_id IS NOT NULL AND ` + liveEventWaiterSQL + `)
  OR (w.workflow_id IS NOT NULL AND ` + liveRunWaiterSQL + `))`

// nullable is s, or NULL for "".
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// EnrollMachinePoolWaiter puts w in its pool's queue, or, when it is already
// there, refreshes its priority, disk and last_seen_at (to now) and keeps its place
// (seq and enqueued_at are fixed at first enrollment). An event waiter is
// removed from every other pool's queue: its trigger now places on this one.
func EnrollMachinePoolWaiter(ctx context.Context, db orm.Context, w *core.MachinePoolWaiter, now time.Time) error {
	if w == nil || w.MachinePoolID == "" || w.Key == "" || (w.TriggerEventID == "") == (w.WorkflowID == "") {
		return errors.New("invalid machine pool waiter")
	}
	_, err := db.Bun().NewRaw(`
INSERT INTO machine_pool_waiters (machine_pool_id, waiter_key, user_id, project_id, trigger_event_id, workflow_id, scope, priority, enqueued_at, last_seen_at, min_free_disk, disk_per_run)
VALUES (?0, ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?8, ?9, ?10)
ON CONFLICT (machine_pool_id, waiter_key) DO UPDATE SET
    priority = EXCLUDED.priority,
    min_free_disk = EXCLUDED.min_free_disk, disk_per_run = EXCLUDED.disk_per_run,
    last_seen_at = GREATEST(machine_pool_waiters.last_seen_at, EXCLUDED.last_seen_at)`,
		w.MachinePoolID, w.Key, w.UserID, w.ProjectID, nullable(w.TriggerEventID), nullable(w.WorkflowID), w.Scope, w.Priority, now, int64(w.Disk.MinFreeBytes), int64(w.Disk.PerRunBytes)).Exec(ctx)
	if err != nil {
		return fmt.Errorf("enroll %s in machine pool %s: %w", w.Key, w.MachinePoolID, err)
	}
	if w.TriggerEventID != "" {
		if _, err := db.Bun().NewRaw(`DELETE FROM machine_pool_waiters WHERE trigger_event_id = ?0 AND machine_pool_id <> ?1`,
			w.TriggerEventID, w.MachinePoolID).Exec(ctx); err != nil {
			return fmt.Errorf("dequeue event %s from other pools: %w", w.TriggerEventID, err)
		}
	}
	return nil
}

// machinePoolWaiterRow is a waiter as ListMachinePoolWaiters reads it.
type machinePoolWaiterRow struct {
	MachinePoolID  string    `bun:"machine_pool_id"`
	WaiterKey      string    `bun:"waiter_key"`
	UserID         string    `bun:"user_id"`
	ProjectID      string    `bun:"project_id"`
	TriggerEventID string    `bun:"trigger_event_id"`
	WorkflowID     string    `bun:"workflow_id"`
	Scope          string    `bun:"scope"`
	Priority       int       `bun:"priority"`
	Seq            int64     `bun:"seq"`
	EnqueuedAt     time.Time `bun:"enqueued_at"`
	LastSeenAt     time.Time `bun:"last_seen_at"`
	EventKind      string    `bun:"event_kind"`
	DedupeKey      string    `bun:"dedupe_key"`
	TriggerID      string    `bun:"trigger_id"`
	Workflow       string    `bun:"workflow"`
	ChatID         string    `bun:"chat_id"`
	MinFreeDisk    int64     `bun:"min_free_disk"`
	DiskPerRun     int64     `bun:"disk_per_run"`
}

// ListMachinePoolWaiters is poolID's waiters that still wait (liveWaiterSQL),
// by declared priority then seq. Whether each is still asking (last_seen_at)
// and its place by effective priority are machinepool's to judge.
func ListMachinePoolWaiters(ctx context.Context, db orm.Context, poolID string) ([]core.MachinePoolWaiter, error) {
	var rows []machinePoolWaiterRow
	err := db.Bun().NewRaw(`
SELECT w.machine_pool_id, w.waiter_key, w.user_id, w.project_id,
    COALESCE(w.trigger_event_id, '') AS trigger_event_id, COALESCE(w.workflow_id, '') AS workflow_id,
    w.scope, w.priority, w.seq, w.enqueued_at, w.last_seen_at, w.min_free_disk, w.disk_per_run,
    COALESCE(e.kind, '') AS event_kind, COALESCE(e.dedupe_key, '') AS dedupe_key,
    COALESCE(e.trigger_id, '') AS trigger_id,
    COALESCE(t.workflow, rw.workflow_name, '') AS workflow,
    COALESCE(rw.chat_id, e.chat_id, '') AS chat_id
FROM machine_pool_waiters w
LEFT JOIN trigger_events e ON e.id = w.trigger_event_id
LEFT JOIN triggers t ON t.id = e.trigger_id
LEFT JOIN workflows rw ON rw.id = w.workflow_id
WHERE w.machine_pool_id = ?0 AND `+liveWaiterSQL+`
ORDER BY w.priority DESC, w.seq`, poolID).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("list the waiters of machine pool %s: %w", poolID, err)
	}
	out := make([]core.MachinePoolWaiter, len(rows))
	for i, r := range rows {
		out[i] = core.MachinePoolWaiter{
			MachinePoolID: r.MachinePoolID, Key: r.WaiterKey, UserID: r.UserID, ProjectID: r.ProjectID,
			TriggerEventID: r.TriggerEventID, WorkflowID: r.WorkflowID, Scope: r.Scope,
			Priority: r.Priority, Seq: r.Seq, EnqueuedAt: r.EnqueuedAt, LastSeenAt: r.LastSeenAt,
			EventKind: core.TriggerEventKind(r.EventKind), DedupeKey: r.DedupeKey, TriggerID: r.TriggerID,
			Workflow: r.Workflow, ChatID: r.ChatID,
			Disk: core.PlacementDisk{MinFreeBytes: uint64(r.MinFreeDisk), PerRunBytes: uint64(r.DiskPerRun)},
		}
	}
	return out, nil
}

// ListMachinePoolsWithEventWaiters is the pools at least one trigger firing
// still waits for (liveEventWaiterSQL), by id: the pools the redriver's pool
// wake looks at.
func ListMachinePoolsWithEventWaiters(ctx context.Context, db orm.Context, limit int) ([]*core.MachinePool, error) {
	if limit <= 0 {
		limit = 200
	}
	var rows []*MachinePool
	err := db.Bun().NewRaw(`SELECT `+columnsOf[MachinePool]("machine_pools")+` FROM machine_pools
WHERE machine_pools.id IN (
    SELECT w.machine_pool_id FROM machine_pool_waiters w
    WHERE w.trigger_event_id IS NOT NULL AND `+liveEventWaiterSQL+`)
ORDER BY machine_pools.id LIMIT ?0`, limit).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("list machine pools with waiting firings: %w", err)
	}
	return scanMachinePools(rows)
}

// DequeueMachinePoolWaiter removes key from poolID's queue: the run it names
// was placed (in the placing transaction) or no longer waits.
func DequeueMachinePoolWaiter(ctx context.Context, db orm.Context, poolID, key string) error {
	if _, err := db.Bun().NewRaw(`DELETE FROM machine_pool_waiters WHERE machine_pool_id = ?0 AND waiter_key = ?1`, poolID, key).Exec(ctx); err != nil {
		return fmt.Errorf("dequeue %s from machine pool %s: %w", key, poolID, err)
	}
	return nil
}

// DequeueTriggerEventPoolWaits removes a firing from every pool's queue.
func DequeueTriggerEventPoolWaits(ctx context.Context, db orm.Context, eventID string) error {
	if _, err := db.Bun().NewRaw(`DELETE FROM machine_pool_waiters WHERE trigger_event_id = ?0`, eventID).Exec(ctx); err != nil {
		return fmt.Errorf("dequeue event %s from machine pools: %w", eventID, err)
	}
	return nil
}

// PruneMachinePoolWaiters deletes up to limit waiters that no longer wait
// (liveWaiterSQL is false) or have not asked since staleBefore, and returns
// how many it deleted. A waiter that merely stopped asking for a while is
// not counted (machinepool.WaiterTTL) but keeps its place until staleBefore,
// so a firing the redriver is slow to fire again does not lose it.
func PruneMachinePoolWaiters(ctx context.Context, db orm.Context, staleBefore time.Time, limit int) (int64, error) {
	if limit <= 0 {
		limit = 500
	}
	res, err := db.Bun().NewRaw(`
DELETE FROM machine_pool_waiters d
WHERE (d.machine_pool_id, d.waiter_key) IN (
    SELECT w.machine_pool_id, w.waiter_key FROM machine_pool_waiters w
    WHERE w.last_seen_at < ?0 OR NOT `+liveWaiterSQL+`
    LIMIT ?1)`, staleBefore, limit).Exec(ctx)
	if err != nil {
		return 0, fmt.Errorf("prune machine pool waiters: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// RecordTriggerEventPlacementPriority records the placement priority a firing
// was resolved to, unless one is recorded already: it is resolved once.
func RecordTriggerEventPlacementPriority(ctx context.Context, db orm.Context, eventID string, priority int32) error {
	if _, err := db.Bun().NewRaw(`UPDATE trigger_events SET placement_priority = ?1 WHERE id = ?0 AND placement_priority IS NULL`,
		eventID, priority).Exec(ctx); err != nil {
		return fmt.Errorf("record the placement priority of event %s: %w", eventID, err)
	}
	return nil
}

// GetChatPlacementPriority is the placement priority recorded on the firing
// that launched chatID, or nil when no firing launched it or none was
// recorded: what a `daemon: {pool: …}` placement of the chat's runs waits at.
func GetChatPlacementPriority(ctx context.Context, db orm.Context, chatID string) (*int32, error) {
	var priority int32
	err := db.Bun().NewRaw(`SELECT placement_priority FROM trigger_events
WHERE chat_id = ?0 AND placement_priority IS NOT NULL ORDER BY created_at, id LIMIT 1`, chatID).Scan(ctx, &priority)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the placement priority of chat %s: %w", chatID, err)
	}
	return &priority, nil
}

// RecordTriggerEventPlacementDisk records the disk a firing's workflow asks of
// a pool member, over what an earlier fire of it recorded: the latest fire's is
// what the run it launches holds.
func RecordTriggerEventPlacementDisk(ctx context.Context, db orm.Context, eventID string, disk core.PlacementDisk) error {
	if _, err := db.Bun().NewRaw(`UPDATE trigger_events SET placement_min_free_disk = ?1, placement_disk_per_run = ?2 WHERE id = ?0`,
		eventID, int64(disk.MinFreeBytes), int64(disk.PerRunBytes)).Exec(ctx); err != nil {
		return fmt.Errorf("record the placement disk of event %s: %w", eventID, err)
	}
	return nil
}

// GetChatPlacementDisk is the placement disk recorded on the firing that
// launched chatID, or nil when no firing launched it or none was recorded.
func GetChatPlacementDisk(ctx context.Context, db orm.Context, chatID string) (*core.PlacementDisk, error) {
	var minFree, perRun *int64
	err := db.Bun().NewRaw(`SELECT placement_min_free_disk, placement_disk_per_run FROM trigger_events
WHERE chat_id = ?0 AND (placement_min_free_disk IS NOT NULL OR placement_disk_per_run IS NOT NULL)
ORDER BY created_at, id LIMIT 1`, chatID).Scan(ctx, &minFree, &perRun)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the placement disk of chat %s: %w", chatID, err)
	}
	return placementDiskOf(minFree, perRun), nil
}

// placementBytes is one size of disk as stored: NULL when none is asked for.
func placementBytes(disk *core.PlacementDisk, size func(core.PlacementDisk) uint64) *int64 {
	if disk == nil {
		return nil
	}
	n := int64(size(*disk))
	return &n
}

// placementDiskOf reads placementBytes back; nil when both are NULL.
func placementDiskOf(minFree, perRun *int64) *core.PlacementDisk {
	if minFree == nil && perRun == nil {
		return nil
	}
	disk := &core.PlacementDisk{}
	if minFree != nil {
		disk.MinFreeBytes = uint64(*minFree)
	}
	if perRun != nil {
		disk.PerRunBytes = uint64(*perRun)
	}
	return disk
}
