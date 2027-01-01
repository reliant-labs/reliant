package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun/dialect/pgdialect"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// TriggerCapacityScope identifies a workflow's trigger pool independently of
// mutable activation rows. The caller supplies the resolved workflow ref, never
// its display title. A deleted activation/chat cannot erase occupied capacity.
type TriggerCapacityScope struct {
	UserID    string
	ProjectID string
	// WorkflowRef names the pool within the owner's project
	// (trigger_events.capacity_workflow_ref): the workflow ref (its Key) for
	// the pool every activation of the workflow shares, or
	// ActivationCapacityPool of it for an activation with its own caps.
	WorkflowRef string
}

func (s TriggerCapacityScope) valid() bool {
	return s.UserID != "" && s.ProjectID != "" && s.WorkflowRef != ""
}

// activationPoolSeparator joins a workflow ref and an activation's id into the
// name of the activation's own pool. A workflow ref's key is
// `project://<slug>` or `builtin://<name>` (workflowref.Ref.Key), which never
// holds it, so an activation pool never collides with a workflow's.
const activationPoolSeparator = "#activation:"

// ActivationCapacityPool is the TriggerCapacityScope.WorkflowRef of the pool
// of one activation (triggerID) that overrides its workflow's caps
// (core.Trigger.Concurrency): its runs count only against its own caps, never
// against the workflow's shared pool or another activation's. Every capacity
// query, the scope lock and the redriver key on the full value, so the pool is
// separate without a column of its own.
func ActivationCapacityPool(workflowRef, triggerID string) string {
	return workflowRef + activationPoolSeparator + triggerID
}

// triggerCapacityLockKey is the advisory lock key of scope. JSON framing
// prevents ambiguous concatenated scope components. Hash collisions only
// serialize unrelated pools; correctness never uses the hash for identity.
// Every query below compares all scope columns explicitly.
func triggerCapacityLockKey(scope TriggerCapacityScope) (string, error) {
	key, err := json.Marshal([]string{scope.UserID, scope.ProjectID, scope.WorkflowRef})
	if err != nil {
		return "", err
	}
	return "trigger-capacity:" + string(key), nil
}

func lockTriggerCapacity(ctx context.Context, db orm.Context, scope TriggerCapacityScope) error {
	if !orm.InTx(ctx) {
		return errors.New("trigger capacity requires the launch transaction")
	}
	key, err := triggerCapacityLockKey(scope)
	if err != nil {
		return err
	}
	_, err = db.Bun().NewRaw(`SELECT pg_advisory_xact_lock(hashtextextended(?::text, 0))`, key).Exec(ctx)
	return err
}

// RescopeTriggerCapacityEvents moves every waiting firing of triggerID from
// the pool from to the pool to, both of its owner and project: the pool its
// activation's runs count in changed (its concurrency overrides were set or
// cleared, or it names another workflow), and its queued firings follow it
// rather than being dropped. Each keeps its capacity_order, key and priority,
// so the moved firings keep their relative order, ahead of anything that
// enrolled in to after them. Launched runs are never moved: each finishes
// counted in the pool it launched in, so until they end both pools may run up
// to their caps. moved is how many firings moved; a retry moves none.
//
// Under the trigger's FOR SHARE fence (a merge moving the trigger to another
// project waits, or is seen and refused with ErrTriggerCapacityScopeMoved) and
// both pools' scope locks, taken in lock-key order so two rescopes in opposite
// directions cannot deadlock. A launch takes one scope lock, never two, so it
// cannot form a cycle with this.
func RescopeTriggerCapacityEvents(ctx context.Context, db orm.Context, triggerID string, from, to TriggerCapacityScope) (moved int, err error) {
	if triggerID == "" || !from.valid() || !to.valid() || from.UserID != to.UserID || from.ProjectID != to.ProjectID {
		return 0, errors.New("invalid trigger capacity rescope")
	}
	if from == to {
		return 0, nil
	}
	fromKey, err := triggerCapacityLockKey(from)
	if err != nil {
		return 0, err
	}
	toKey, err := triggerCapacityLockKey(to)
	if err != nil {
		return 0, err
	}
	first, second := from, to
	if toKey < fromKey {
		first, second = to, from
	}
	err = db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		if err := fenceTriggerCapacityScope(ctx, db, &core.TriggerEvent{TriggerID: &triggerID}, to); err != nil {
			return err
		}
		if err := lockTriggerCapacity(ctx, db, first); err != nil {
			return err
		}
		if err := lockTriggerCapacity(ctx, db, second); err != nil {
			return err
		}
		res, err := db.Bun().NewRaw(`UPDATE trigger_events SET capacity_workflow_ref = ?
WHERE trigger_id = ? AND user_id = ? AND capacity_project_id = ? AND capacity_workflow_ref = ?
  AND capacity_order IS NOT NULL AND outcome = 'pending'`,
			to.WorkflowRef, triggerID, from.UserID, from.ProjectID, from.WorkflowRef).Exec(ctx)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		moved = int(n)
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("move the waiting firings of trigger %s to its new capacity pool: %w", triggerID, err)
	}
	return moved, nil
}

// ErrTriggerCapacityScopeMoved refuses enrolling a firing in a capacity scope
// whose project is no longer its trigger's: the trigger moved (MergeProjects)
// after the fire read it. Nothing is written; the fire fails and is retried,
// and the retry reads the trigger, and so the scope, again.
var ErrTriggerCapacityScopeMoved = errors.New("the trigger moved to another project since its firing read it; the fire is retried")

// fenceTriggerCapacityScope holds the event's trigger FOR SHARE for the rest of
// the enrollment and refuses a scope that is not the trigger's project now
// (ErrTriggerCapacityScopeMoved). The share lock conflicts with the trigger
// lock MergeProjects takes before it counts the source's queued firings, so an
// enrollment either commits before that count (which then sees it and refuses
// the merge) or waits for the merge and finds the trigger moved; a firing is
// never admitted to a bucket its trigger has left. Taken before the capacity
// advisory lock: row lock, then advisory, the order a launch takes them in.
// An event with no trigger (ad hoc kinds), or whose trigger is gone, is not
// fenced.
func fenceTriggerCapacityScope(ctx context.Context, db orm.Context, ev *core.TriggerEvent, scope TriggerCapacityScope) error {
	if ev.TriggerID == nil || *ev.TriggerID == "" {
		return nil
	}
	var project []*string
	if err := db.Bun().NewRaw(`SELECT project_id FROM triggers WHERE id = ? FOR SHARE`, *ev.TriggerID).
		Scan(ctx, &project); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("lock the firing's trigger: %w", err)
	}
	if len(project) == 1 && (project[0] == nil || *project[0] != scope.ProjectID) {
		return ErrTriggerCapacityScopeMoved
	}
	return nil
}

// TriggerCapacitySuperseded is the outcome_detail of a waiting event that a
// newer event of the same concurrency key replaced (`waiting: latest`). The
// event is settled skipped: superseding is the policy working, not a failure.
const TriggerCapacitySuperseded = "superseded by a newer firing (concurrency waiting: latest)"

// EnqueueTriggerCapacity durably records a filtered trigger event and assigns
// its immutable arrival ordinal, with its CapacityRunningKey and
// CapacityPriority, under the same lock used at launch. It is safe to retry
// after commit/ack loss. It does not claim a slot or create a chat.
//
// An event with a CapacityKey also supersedes, in the same transaction, every
// older WAITING event of its scope and key: they settle skipped with
// TriggerCapacitySuperseded. Launched events are never touched, and a retried
// enrollment supersedes nothing more.
func EnqueueTriggerCapacity(ctx context.Context, db orm.Context, ev *core.TriggerEvent, scope TriggerCapacityScope) error {
	_, err := EnqueueTriggerCapacitySuperseding(ctx, db, ev, scope)
	return err
}

// EnqueueTriggerCapacitySuperseding is EnqueueTriggerCapacity, returning the
// waiting events the enrollment superseded, as it left them (settled
// skipped), so each can be accounted for: the firer opens a
// trigger.fire span per event. Empty when it superseded none.
func EnqueueTriggerCapacitySuperseding(ctx context.Context, db orm.Context, ev *core.TriggerEvent, scope TriggerCapacityScope) ([]*core.TriggerEvent, error) {
	var superseded []*core.TriggerEvent
	if ev == nil || !scope.valid() || ev.UserID != scope.UserID || (ev.Outcome != core.TriggerEventPending && ev.Outcome != core.TriggerEventLaunched) {
		return nil, errors.New("invalid trigger capacity intent")
	}
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		superseded = nil // a retried transaction starts over
		if err := fenceTriggerCapacityScope(ctx, db, ev, scope); err != nil {
			return err
		}
		if err := lockTriggerCapacity(ctx, db, scope); err != nil {
			return err
		}
		if _, err := InsertTriggerEventIfAbsent(ctx, db, ev); err != nil {
			return err
		}
		var row struct {
			ID          string
			UserID      string
			ProjectID   *string `bun:"capacity_project_id"`
			WorkflowRef *string `bun:"capacity_workflow_ref"`
		}
		err := db.Bun().NewRaw(`SELECT id, user_id, capacity_project_id, capacity_workflow_ref
FROM trigger_events WHERE kind = ? AND dedupe_key IN (?) FOR UPDATE`, ev.Kind, orm.ArgList(TriggerEventKeys(ev.Kind, ev.DedupeKey))).Scan(ctx, &row)
		if err != nil {
			return err
		}
		if row.UserID != scope.UserID {
			return errors.New("trigger capacity owner mismatch")
		}
		if row.ProjectID != nil || row.WorkflowRef != nil {
			if row.ProjectID == nil || row.WorkflowRef == nil || *row.ProjectID != scope.ProjectID || *row.WorkflowRef != scope.WorkflowRef {
				return errors.New("trigger capacity scope is immutable")
			}
			return nil
		}
		var order int64
		err = db.Bun().NewRaw(`UPDATE trigger_events
SET capacity_project_id = ?, capacity_workflow_ref = ?, capacity_key = ?, capacity_running_key = ?, capacity_priority = ?,
  capacity_order = nextval('trigger_capacity_order_seq')
WHERE id = ? AND outcome = 'pending' AND capacity_order IS NULL
RETURNING capacity_order`, scope.ProjectID, scope.WorkflowRef, ev.CapacityKey, ev.CapacityRunningKey, ev.CapacityPriority, row.ID).Scan(ctx, &order)
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("cannot enroll an already settled trigger event")
		}
		if err != nil {
			return err
		}
		if ev.CapacityKey == nil {
			return nil
		}
		var rows []*TriggerEvent
		err = db.Bun().NewRaw(`UPDATE trigger_events
SET outcome = 'skipped', outcome_detail = ?
WHERE user_id = ? AND capacity_project_id = ? AND capacity_workflow_ref = ? AND capacity_key = ?
  AND outcome = 'pending' AND capacity_order < ?
RETURNING `+columnsOf[TriggerEvent]("trigger_events"),
			TriggerCapacitySuperseded, scope.UserID, scope.ProjectID, scope.WorkflowRef, *ev.CapacityKey, order).Scan(ctx, &rows)
		if err != nil {
			return fmt.Errorf("supersede waiting trigger events: %w", err)
		}
		for _, row := range rows {
			settled, err := triggerEventToCore(row)
			if err != nil {
				return err
			}
			superseded = append(superseded, settled)
		}
		if len(rows) == 0 {
			return nil
		}
		// It takes over the longest wait among the events it replaced
		// (capacityWaitingSinceOf).
		since := rows[0].CreatedAt
		for _, row := range rows {
			for _, t := range []*time.Time{&row.CreatedAt, row.CapacityCheckedAt} {
				if t != nil && t.Before(since) {
					since = *t
				}
			}
		}
		if _, err := db.Bun().NewRaw(`UPDATE trigger_events SET capacity_checked_at = ? WHERE id = ?`, since, row.ID).Exec(ctx); err != nil {
			return fmt.Errorf("keep the waiting time of superseded trigger events: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return superseded, nil
}

// TriggerCapacityLimits is a workflow's admission policy as one launch sees
// it: the caps resolved for the firing's trigger now. They are not stored on
// the waiting events, so a changed policy applies to the events already
// waiting.
type TriggerCapacityLimits struct {
	// MaxRunning bounds the scope's running runs. Required (> 0); a policy
	// with only a per-key cap passes TriggerCapacityUnbounded.
	MaxRunning uint32
	// MaxRunningPerKey bounds the launched runs of one capacity_running_key.
	// 0 is no per-key cap. An event with no running key is never held by it.
	MaxRunningPerKey uint32
	// ExpiredBefore is the expiry cutoff: a waiting event recorded before it
	// is never admitted, and the scope admits the next one past it. The zero
	// time expires nothing. The redriver settles expired events
	// (ExpirePendingTriggerCapacityEvents); admission only refuses them, so an
	// event the redriver has not reached yet can never launch late.
	ExpiredBefore time.Time
	// MaxAgedPriority is the highest priority waiting raises a firing to
	// (concurrency.max_aged_priority). Nil: waiting raises none.
	MaxAgedPriority *int64
}

// maxAgedPriority is MaxAgedPriority as the admission query binds it: NULL for
// none.
func (l TriggerCapacityLimits) maxAgedPriority() any {
	if l.MaxAgedPriority == nil {
		return nil
	}
	return *l.MaxAgedPriority
}

// expiredBefore is ExpiredBefore as the admission query binds it: NULL for
// none.
func (l TriggerCapacityLimits) expiredBefore() any {
	if l.ExpiredBefore.IsZero() {
		return nil
	}
	return l.ExpiredBefore.UTC()
}

// TriggerCapacityUnbounded is the MaxRunning of a policy that caps only per
// key. It fits capacity_limit, the integer a parked run resumes against.
const TriggerCapacityUnbounded = math.MaxInt32

func (l TriggerCapacityLimits) valid() bool {
	return l.MaxRunning > 0 && l.MaxRunning <= TriggerCapacityUnbounded
}

// occupiedForAdmission is the slot predicate queued admission counts, over an
// alias named occupied: a launched run that was not released, unless it is
// parked on a provider (ParkTriggerCapacity) and has not asked for its slot
// back. A parked run that asked is ahead of every queued firing, so it counts.
const occupiedForAdmission = `occupied.capacity_order IS NOT NULL AND occupied.outcome = 'launched'
       AND NOT occupied.capacity_released
       AND (occupied.capacity_parked_at IS NULL OR occupied.capacity_resume_requested_at IS NOT NULL)`

// occupiedForKey is the per-key cap's predicate, over the alias occupied: a
// launched run of the key that was not released. A run parked on a provider
// gives back its workflow-wide slot but keeps its key's: the cap is about the
// subject (one run per pull request), and the parked run still owns it and
// resumes without asking the key.
const occupiedForKey = `occupied.capacity_order IS NOT NULL AND occupied.outcome = 'launched'
       AND NOT occupied.capacity_released`

// capacityTargetOf is the placement target of the trigger event aliased
// alias, as SQL: the machine pool its trigger places runs on, or the empty string for a
// trigger bound to one machine or none, and for an event whose trigger is gone
// or that has none. It is read from the trigger as it is now, which is where
// the event's run will be placed.
//
// A scope keeps one admission queue per placement target (bug 91fc4fc4). A
// queue head its pool cannot place (every member full) waits, and only events
// bound for that same pool wait behind it: a firing for another pool, which
// has free members, is admitted past it. With one shared queue, a pr-reliant
// head waiting on a full ovh pool held every pr-forge firing back while the
// cicd pool sat idle.
func capacityTargetOf(alias string) string {
	return `COALESCE((SELECT target.machine_pool_id FROM triggers target WHERE target.id = ` + alias + `.trigger_id), '')`
}

// admissibleTriggerCapacitySQL selects, over the alias event, the waiting
// events a scope could admit now: the waiting events, of every placement
// target, that their key's running cap does not hold back, provided the scope
// has a free slot at all. nextAdmissibleTriggerCapacitySQL and
// admissibleTriggerCapacityHeadsSQL order and narrow it.
//
// An event whose key is at its cap is passed over rather than blocking the
// queue: one busy pull request must not stop every other one behind it. It
// keeps its place, and is admitted once its key frees a slot.
//
// An expired event (recorded before ExpiredBefore) is passed over too, and
// never admitted: it is the redriver's to settle.
//
// Parameters: ?0 user, ?1 project, ?2 workflow ref, ?3 MaxRunning,
// ?4 MaxRunningPerKey, ?5 ExpiredBefore (NULL for none), ?6 MaxAgedPriority
// (NULL for none; read by the order, admissionMaxAged). The waiting scan is
// trigger_events_capacity_waiting; the occupied counts read
// trigger_events_capacity_occupied, a handful of rows. The slot count is the
// scope's, over every target: max_running bounds the workflow, not a pool.
const admissibleTriggerCapacitySQL = ` FROM trigger_events event
WHERE event.user_id = ?0 AND event.capacity_project_id = ?1 AND event.capacity_workflow_ref = ?2
  AND event.capacity_order IS NOT NULL AND event.outcome = 'pending'
  AND (?5::timestamptz IS NULL OR event.created_at >= ?5::timestamptz)
  AND (SELECT count(*) FROM trigger_events occupied
    WHERE occupied.user_id = ?0 AND occupied.capacity_project_id = ?1 AND occupied.capacity_workflow_ref = ?2
      AND ` + occupiedForAdmission + `
  ) < ?3
  AND (?4 = 0 OR event.capacity_running_key IS NULL OR (SELECT count(*) FROM trigger_events occupied
    WHERE occupied.user_id = ?0 AND occupied.capacity_project_id = ?1 AND occupied.capacity_workflow_ref = ?2
      AND occupied.capacity_running_key = event.capacity_running_key
      AND ` + occupiedForKey + `
  ) < ?4)`

// capacityAdmissionOrderOf is a queue's admission order, as SQL over the
// trigger event aliased alias: highest effective priority, then oldest
// capacity_order. It is the only spelling of that order.
//
// The effective priority is capacity_priority (NULL being 0), raised by waiting
// as a machine pool's queue raises its waiters (machinepool.EffectivePriority):
// one more for every core.PriorityAgingInterval since the firing began to wait
// (capacityWaitingSinceOf). maxAged, a SQL value, is the highest priority
// waiting raises a firing to (TriggerCapacityLimits.MaxAgedPriority): a firing
// declared above it keeps its own, and NULL ages nothing, so a higher-priority
// firing always goes first. With no priority this is FIFO. The sum is numeric:
// a priority may be any int64.
//
// With maxAged, equals go by who has waited longest before capacity_order: at
// the limit nothing rises further, and a firing that keeps being replaced
// (waiting: latest) gets a new capacity_order each time, so by that alone it
// would lose every tie there.
func capacityAdmissionOrderOf(alias, maxAged string) string {
	declared := `COALESCE(` + alias + `.capacity_priority, 0)`
	return fmt.Sprintf(`GREATEST(%[1]s, LEAST(COALESCE(%[2]s, %[1]s),
  %[1]s + GREATEST(0, floor(extract(epoch FROM now() - %[3]s)::numeric / %[4]d)))) DESC,
  CASE WHEN %[2]s IS NOT NULL THEN %[3]s END, %[5]s.capacity_order`,
		declared, maxAged, capacityWaitingSinceOf(alias), int(core.PriorityAgingInterval.Seconds()), alias)
}

// admissionMaxAged is capacityAdmissionOrderOf's maxAged in the queries built
// on admissibleTriggerCapacitySQL.
const admissionMaxAged = `?6::bigint`

// capacityWaitingSinceOf is when the waiting trigger event aliased alias began
// to wait, as SQL: its created_at, or, for one that replaced an older waiting
// event of its key (waiting: latest), when that one began to. Without that a
// key replaced more often than every core.PriorityAgingInterval never ages.
// Only the order counts from here; an event still expires a day after its own
// created_at.
//
// The inherited time is kept in capacity_checked_at, which otherwise only a
// launched event has (ListTriggerCapacityExecutionBatch, when its slot was last
// checked). Once the event launches, its old value only means that its slot has
// not been checked yet, and the first check overwrites it.
func capacityWaitingSinceOf(alias string) string {
	return fmt.Sprintf(`LEAST(%[1]s.created_at, %[1]s.capacity_checked_at)`, alias)
}

// nextAdmissibleTriggerCapacitySQL selects the waiting event the queue of one
// placement target admits next, or no row: the first admissible event of that
// target in admission order. ?7 is the target (capacityTargetOf), or NULL for
// the first admissible event of any target. With no priority, no per-key cap
// and one target this is exactly the FIFO head, when a slot is free.
var nextAdmissibleTriggerCapacitySQL = admissibleTriggerCapacitySQL + `
  AND (?7::text IS NULL OR ` + capacityTargetOf("event") + ` = ?7::text)
ORDER BY ` + capacityAdmissionOrderOf("event", admissionMaxAged) + `
LIMIT 1`

// admissibleTriggerCapacityHeadsSQL selects the head of every placement
// target's queue: for each target, the event nextAdmissibleTriggerCapacitySQL
// names for it. The selected columns are prefixed by the caller.
var admissibleTriggerCapacityHeadsSQL = admissibleTriggerCapacitySQL + `
ORDER BY ` + capacityTargetOf("event") + `, ` + capacityAdmissionOrderOf("event", admissionMaxAged)

// NextAdmissibleTriggerCapacityEvent returns the first waiting event, of any
// placement target, the scope would admit now, or nil when nothing waits,
// every waiting event is held by its key's cap, or the scope is full. Each
// target's queue admits its own head (NextAdmissibleTriggerCapacityEvents
// lists them all); this is the first of those in admission order. Outside the
// launch lock it is a hint: the event's own fire decides, under the lock.
func NextAdmissibleTriggerCapacityEvent(ctx context.Context, db orm.Context, scope TriggerCapacityScope, limits TriggerCapacityLimits) (*core.TriggerEvent, error) {
	if !scope.valid() || !limits.valid() {
		return nil, errors.New("invalid trigger capacity policy")
	}
	var rows []*TriggerEvent
	err := db.Bun().NewRaw(`SELECT `+columnsOf[TriggerEvent]("event")+nextAdmissibleTriggerCapacitySQL,
		scope.UserID, scope.ProjectID, scope.WorkflowRef, limits.MaxRunning, limits.MaxRunningPerKey, limits.expiredBefore(), limits.maxAgedPriority(), nil).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("find the next admissible trigger capacity event: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return triggerEventToCore(rows[0])
}

// NextAdmissibleTriggerCapacityEvents returns the event each placement
// target's queue would admit now, at most one per target, in admission order
// (capacityAdmissionOrderOf): the events CanLaunchTriggerCapacity may
// admit. Empty when nothing waits, every waiting event is held by its key's
// cap, or the scope is full. Outside the launch lock it is a hint: each
// event's own fire decides, under the lock.
func NextAdmissibleTriggerCapacityEvents(ctx context.Context, db orm.Context, scope TriggerCapacityScope, limits TriggerCapacityLimits) ([]*core.TriggerEvent, error) {
	if !scope.valid() || !limits.valid() {
		return nil, errors.New("invalid trigger capacity policy")
	}
	var rows []*TriggerEvent
	err := db.Bun().NewRaw(`SELECT `+columnsOf[TriggerEvent]("heads")+` FROM (SELECT DISTINCT ON (`+capacityTargetOf("event")+`) event.*`+admissibleTriggerCapacityHeadsSQL+`) heads
ORDER BY `+capacityAdmissionOrderOf("heads", admissionMaxAged),
		scope.UserID, scope.ProjectID, scope.WorkflowRef, limits.MaxRunning, limits.MaxRunningPerKey, limits.expiredBefore(), limits.maxAgedPriority()).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("find the admissible trigger capacity events: %w", err)
	}
	out := make([]*core.TriggerEvent, 0, len(rows))
	for _, row := range rows {
		ev, err := triggerEventToCore(row)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, nil
}

// CanLaunchTriggerCapacity checks admission order and capacity inside the
// caller's launch transaction: eventID may launch only if it is the event its
// placement target's queue admits next (NextAdmissibleTriggerCapacityEvents)
// under the scope's lock. Events bound for different machine pools never wait
// for each other's pools; they share only the scope's slots. The caller
// MUST claim the pending event in that same transaction before releasing the
// lock (ClaimPendingTriggerEvent already does this).
// Missing terminal evidence retains a slot, including half-starts, paused runs,
// deleted chats and unknown statuses. Only the Temporal-confirmed release flag
// frees capacity; best-effort chat/run status never releases a slot. The one
// exception is a run parked on a provider, which holds no workflow-wide slot
// while it waits (ParkTriggerCapacity).
//
// An admitted event is stamped with limits.MaxRunning: the cap a parked run
// resumes against (ResumeTriggerCapacity).
func CanLaunchTriggerCapacity(ctx context.Context, db orm.Context, eventID string, scope TriggerCapacityScope, limits TriggerCapacityLimits) (bool, error) {
	if !scope.valid() || eventID == "" || !limits.valid() {
		return false, errors.New("invalid trigger capacity policy")
	}
	if err := lockTriggerCapacity(ctx, db, scope); err != nil {
		return false, err
	}
	var target []string
	if err := db.Bun().NewRaw(`SELECT `+capacityTargetOf("self")+` FROM trigger_events self WHERE self.id = ?`, eventID).Scan(ctx, &target); err != nil {
		return false, fmt.Errorf("read the trigger capacity event's placement target: %w", err)
	}
	if len(target) != 1 {
		return false, nil
	}
	var next []string
	err := db.Bun().NewRaw(`SELECT event.id`+nextAdmissibleTriggerCapacitySQL,
		scope.UserID, scope.ProjectID, scope.WorkflowRef, limits.MaxRunning, limits.MaxRunningPerKey, limits.expiredBefore(), limits.maxAgedPriority(), target[0]).Scan(ctx, &next)
	if err != nil {
		return false, fmt.Errorf("check trigger capacity: %w", err)
	}
	allowed := len(next) == 1 && next[0] == eventID
	if allowed {
		if _, err := db.Bun().NewRaw(`UPDATE trigger_events SET capacity_limit = ? WHERE id = ?`, limits.MaxRunning, eventID).Exec(ctx); err != nil {
			return false, fmt.Errorf("stamp trigger capacity limit: %w", err)
		}
	}
	return allowed, nil
}

// TriggerPullRequestHeadPath is where a GitHub integration firing carries its
// pull request's head commit in trigger_events.payload: the payload is the
// `trigger.payload` a workflow reads, so this is
// trigger.payload.data.pull_request.head.sha. concurrency.cancel_running:
// on_new_head compares it; the firer reads the new firing's from the same path.
var TriggerPullRequestHeadPath = []string{"data", "pull_request", "head", "sha"}

// TriggerCapacityKeyRun is a launched run that still holds a slot of its key,
// as concurrency.cancel_running sees it: which run to cancel, and the pull
// request head its firing carried ("" for none).
type TriggerCapacityKeyRun struct {
	EventID    string `bun:"id"`
	ChatID     string `bun:"chat_id"`
	WorkflowID string `bun:"capacity_workflow_id"`
	FirstRunID string `bun:"capacity_first_run_id"`
	HeadSHA    string `bun:"head_sha"`
}

// TriggerCapacitySupersededPrefix starts the outcome_detail of a launched
// event whose run a newer firing of its key cancelled
// (concurrency.cancel_running).
const TriggerCapacitySupersededPrefix = "superseded by event "

// ListTriggerCapacityKeyRuns returns the launched runs of scope whose
// capacity_running_key is key and that enrolled before order, still holding
// their slot (not released), oldest first. Under max_running_per_key: 1 that
// is at most the one run a newer firing of the key would cancel. A run parked
// on a provider still holds its key's slot (occupiedForKey), so it is listed.
//
// Served by trigger_events_capacity_occupied, like ListTriggerCapacityExecutions.
func ListTriggerCapacityKeyRuns(ctx context.Context, db orm.Context, scope TriggerCapacityScope, key string, order int64) ([]TriggerCapacityKeyRun, error) {
	if !scope.valid() || key == "" {
		return nil, errors.New("invalid trigger capacity key")
	}
	var rows []TriggerCapacityKeyRun
	err := db.Bun().NewRaw(`SELECT id, COALESCE(chat_id, '') AS chat_id,
  COALESCE(capacity_workflow_id, '') AS capacity_workflow_id, COALESCE(capacity_first_run_id, '') AS capacity_first_run_id,
  COALESCE(payload #>> ?::text[], '') AS head_sha
FROM trigger_events
WHERE user_id = ? AND capacity_project_id = ? AND capacity_workflow_ref = ?
  AND capacity_order IS NOT NULL AND outcome = 'launched' AND NOT capacity_released
  AND capacity_running_key = ? AND capacity_order < ?
ORDER BY capacity_order`, pgdialect.Array(TriggerPullRequestHeadPath),
		scope.UserID, scope.ProjectID, scope.WorkflowRef, key, order).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("list the running runs of a trigger capacity key: %w", err)
	}
	return rows, nil
}

// MarkTriggerCapacityRunSuperseded records on a launched event, once its run's
// cancel has succeeded, which newer firing cancelled it: outcome_detail
// becomes TriggerCapacitySupersededPrefix + byEventID. The first firing to
// record it wins. A run that ended on its own (run_status completed or
// failed) is never marked, so a run that finished before the cancel took is
// not misdescribed; its own cancelled status, written as the cancel stopped
// it, is no refusal. marked reports whether this call wrote it.
func MarkTriggerCapacityRunSuperseded(ctx context.Context, db orm.Context, eventID, byEventID string) (marked bool, err error) {
	if eventID == "" || byEventID == "" {
		return false, errors.New("invalid trigger capacity supersede")
	}
	res, err := db.Bun().NewRaw(`UPDATE trigger_events SET outcome_detail = ?
WHERE id = ? AND outcome = 'launched' AND (run_status IS NULL OR run_status = ?) AND outcome_detail = ''`,
		TriggerCapacitySupersededPrefix+byEventID, eventID, core.TriggerRunCancelled).Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("mark a superseded trigger capacity run: %w", err)
	}
	return oneRowTouched(res)
}

// SettleSupersededTriggerCapacityRun records run_status cancelled on the
// launched event of a superseded run whose execution has closed, when the run
// recorded no status itself: a run cancelled cooperatively writes its own
// (the one it ended with stands), but a hard-terminated one runs no code.
func SettleSupersededTriggerCapacityRun(ctx context.Context, db orm.Context, eventID string) error {
	if eventID == "" {
		return errors.New("invalid trigger capacity supersede")
	}
	_, err := db.Bun().NewRaw(`UPDATE trigger_events SET run_status = ?
WHERE id = ? AND outcome = 'launched' AND run_status IS NULL`, core.TriggerRunCancelled, eventID).Exec(ctx)
	if err != nil {
		return fmt.Errorf("settle a superseded trigger capacity run: %w", err)
	}
	return nil
}

// TriggerCapacitySlot names the slot one run holds: its trigger event and the
// exact chain admitted for it. A later chain on the same chat (a human turn)
// never matches.
type TriggerCapacitySlot struct {
	EventID    string
	WorkflowID string
	FirstRunID string
}

func (s TriggerCapacitySlot) valid() bool {
	return s.EventID != "" && s.WorkflowID != "" && s.FirstRunID != ""
}

// heldSlotSQL matches the row of a slot the run still holds or has parked, by
// its event and chain (?0 event, ?1 workflow id, ?2 first run id). A chain not
// yet bound matches on its workflow id; the binding follows.
const heldSlotSQL = `id = ?0 AND capacity_order IS NOT NULL AND outcome = 'launched' AND NOT capacity_released
 AND capacity_workflow_id = ?1 AND (capacity_first_run_id IS NULL OR capacity_first_run_id = ?2)`

// ParkTriggerCapacity gives back the slot of a run that is waiting on a
// provider: until it resumes (ResumeTriggerCapacity) it counts toward neither
// queued admission nor resumes. held is false when the run holds no slot to
// park (it was not capacity-admitted, the slot was released, or the chain is a
// later one); the caller then stops asking. Idempotent.
func ParkTriggerCapacity(ctx context.Context, db orm.Context, slot TriggerCapacitySlot) (held bool, err error) {
	if !slot.valid() {
		return false, errors.New("invalid trigger capacity slot")
	}
	res, err := db.Bun().NewRaw(`UPDATE trigger_events SET capacity_parked_at = COALESCE(capacity_parked_at, now()), capacity_resume_requested_at = NULL
 WHERE `+heldSlotSQL, slot.EventID, slot.WorkflowID, slot.FirstRunID).Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("park trigger capacity: %w", err)
	}
	return oneRowTouched(res)
}

// ResumeTriggerCapacity takes back the slot of a parked run, under the same
// scope lock admission takes. It is granted while fewer than the event's
// admitted cap of the scope's runs are running (not parked); otherwise the run
// is marked as asking, which puts it ahead of every queued firing
// (occupiedForAdmission) without preempting anything, and it asks again later.
//
// held is false when the run holds no slot (see ParkTriggerCapacity); granted
// is then true, as it is for a run that was not parked. A row admitted before
// caps were stamped resumes unconditionally.
func ResumeTriggerCapacity(ctx context.Context, db orm.Context, slot TriggerCapacitySlot) (held, granted bool, err error) {
	if !slot.valid() {
		return false, false, errors.New("invalid trigger capacity slot")
	}
	err = db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		var rows []struct {
			UserID      string  `bun:"user_id"`
			ProjectID   string  `bun:"capacity_project_id"`
			WorkflowRef string  `bun:"capacity_workflow_ref"`
			Parked      bool    `bun:"parked"`
			Limit       *uint32 `bun:"capacity_limit"`
		}
		read := func() error {
			rows = nil
			return db.Bun().NewRaw(`SELECT user_id, capacity_project_id, capacity_workflow_ref, capacity_parked_at IS NOT NULL AS parked, capacity_limit
 FROM trigger_events WHERE `+heldSlotSQL, slot.EventID, slot.WorkflowID, slot.FirstRunID).Scan(ctx, &rows)
		}
		if err := read(); err != nil {
			return err
		}
		if len(rows) == 0 {
			held, granted = false, true
			return nil
		}
		if !rows[0].Parked {
			held, granted = true, true
			return nil
		}
		if err := lockTriggerCapacity(ctx, db, TriggerCapacityScope{UserID: rows[0].UserID, ProjectID: rows[0].ProjectID, WorkflowRef: rows[0].WorkflowRef}); err != nil {
			return err
		}
		// Re-read under the lock: a release or another resume may have landed.
		if err := read(); err != nil {
			return err
		}
		if len(rows) == 0 {
			held, granted = false, true
			return nil
		}
		row := rows[0]
		held = true
		if !row.Parked {
			granted = true
			return nil
		}
		granted = row.Limit == nil
		if !granted {
			var running uint32
			if err := db.Bun().NewRaw(`SELECT count(*) FROM trigger_events occupied
 WHERE occupied.user_id = ? AND occupied.capacity_project_id = ? AND occupied.capacity_workflow_ref = ?
   AND occupied.capacity_order IS NOT NULL AND occupied.outcome = 'launched' AND NOT occupied.capacity_released
   AND occupied.capacity_parked_at IS NULL`, row.UserID, row.ProjectID, row.WorkflowRef).Scan(ctx, &running); err != nil {
				return err
			}
			granted = running < *row.Limit
		}
		if granted {
			_, err := db.Bun().NewRaw(`UPDATE trigger_events SET capacity_parked_at = NULL, capacity_resume_requested_at = NULL WHERE id = ?`, slot.EventID).Exec(ctx)
			return err
		}
		_, err := db.Bun().NewRaw(`UPDATE trigger_events SET capacity_resume_requested_at = COALESCE(capacity_resume_requested_at, now()) WHERE id = ?`, slot.EventID).Exec(ctx)
		return err
	})
	if err != nil {
		return false, false, fmt.Errorf("resume trigger capacity: %w", err)
	}
	return held, granted, nil
}
