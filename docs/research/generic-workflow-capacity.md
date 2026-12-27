# Generic trigger capacity

Opt-in YAML:

```yaml
concurrency:
  max_running: 6
```

Coalescing waiting firings (default `waiting: fifo` keeps every one):

```yaml
concurrency:
  max_running: 1
  waiting: latest
  key: '{{ trigger.payload.attributes.repository }}'
```

Under `waiting: latest` an event's rendered `key` is stored in
`trigger_events.capacity_key` when it is enrolled, and in the same transaction,
under the scope's advisory lock, every older WAITING (`pending`) event of the
scope and key settles `skipped` with the detail `TriggerCapacitySuperseded`.
Launched events are never touched, a retried enrollment supersedes nothing more,
and a key that does not render leaves the event FIFO (never superseded). The key
only groups replacements; `max_running` still bounds the whole pool. "Newest"
is the newest to enroll.

Priority admission and a per-key running cap (pipeline v2, R3):

```yaml
concurrency:
  max_running: 6
  max_running_per_key: 1
  key: '{{ trigger.payload.attributes.repository }}#{{ trigger.payload.pull_request.number }}'
  priority: "'main-red' in trigger.payload.labels ? 10 : 0"
```

Both are fixed on the event when it enrolls, beside `capacity_key`:
`capacity_priority` (the evaluated CEL integer; NULL is 0) and
`capacity_running_key` (the rendered key under `max_running_per_key`; kept apart
from `capacity_key`, the `waiting: latest` supersede group, so a FIFO workflow
can cap per key without superseding). The caps themselves are not stored on
waiting events: each launch passes the policy it resolved now
(`store.TriggerCapacityLimits`).

The scope admits next the first waiting event in admission order, highest
effective priority then oldest `capacity_order`, that its key's cap does not hold, while
the scope has a free slot (`store.NextAdmissibleTriggerCapacityEvents`); the
launch guard admits an event only if it is that one, under the scope's lock. An
event whose key is at its cap is passed over, not blocking the queue behind it.
A run parked on a provider frees its workflow-wide slot but keeps its key's.
Without priority or a per-key cap this is exactly the old FIFO head. The
redriver's per-scope head follows priority, but it cannot know the per-key cap,
so a capped fire that declines hands the turn to the event the scope admits
next (`capacityWake.wakeNext`), as a launch already did.

The effective priority is `capacity_priority`. With `max_aged_priority: N` it is
raised by one for every 15 minutes the event has waited (the step of a machine
pool's queue, `core.PriorityAgingInterval`), up to N and never below its own; so
a stream of firings up to N cannot starve a lower one (reliant#5176), and one
above N still goes first. Of equals the one that has waited longest goes first.
Unset, waiting raises nothing. A firing that replaces a waiting one of its key
(`waiting: latest`) takes over the time that one had waited, kept in
`capacity_checked_at` until it launches (`store.capacityWaitingSinceOf`); it
still expires by its own age.

The redriver does not read the policy, so it nominates each queue's head by
declared priority. When another firing is next, the nominee's fire hands it the
turn: `capacityWake.wakeNext` when the scope declines it, `keepPoolTurn` when its
machine pool is full and declines it first. The second matters: only a firing
that fired while it was next has a place in the pool's queue.

Inside a scope there is one admission queue per placement target: the machine
pool the event's trigger places its run on, read from the trigger as it is now
(one queue for every trigger on a single machine or none, and for an event
with no trigger). Each queue admits its own head, in the order above, while the
scope has a free slot; `max_running` and `max_running_per_key` still count the
whole scope (`store.capacityTargetOf`, `NextAdmissibleTriggerCapacityEvents`).
So a head whose pool is full holds back only firings bound for that same pool,
which could not be placed either. Before (bug 91fc4fc4) the scope had one
queue: a pr-reliant head waiting on a full ovh pool held every pr-forge firing
for the idle cicd pool behind it. The redriver fires each queue's head, and a
launch wakes every queue's head; a pool decline wakes nothing, since no other
queue waits on it, and waking another full pool's head would ping-pong between
them. Priority orders firings within a queue; across pools the scope's slots
go to whichever head fires first.

A pool is scoped to user, project and workflow reference. Trigger events queue
in the existing `trigger_events` table, FIFO unless a priority orders them. Schedule overlap skipping is
replaced by queueing when a cap is configured. Manual trigger fires also obey
the cap. This does not yet cap arbitrary interactive chat starts or bounded
parallel loop iterations.

## Per-activation caps

The workflow's `concurrency:` block is the default for every activation of
it. One activation (a `triggers` row) may override, for itself alone,
`max_running`, `max_running_per_key` and `per_member` (feature request
3e5ef2be): `TriggerConcurrency` on the API (`Trigger.concurrency`, written
through `TriggerDefinition`, `EnableWorkflowRequest` and
`WorkflowTriggerOverride`), `reliant trigger update|activate|create
--max-running/--max-running-per-key/--per-member`, and the activation agent
tools' `max_running`/`max_running_per_key`/`per_member`. Stored in
`triggers.concurrency_*` (NULL: the workflow's). On a write each field is a
patch: unset keeps the stored value, 0 clears it, above 0 sets it.

```bash
# pr-forge (pool pipeline-cicd) at most 4 at once, apart from pr-reliant and
# pr-control-plane, which keep sharing the workflow's max_running: 12.
reliant trigger update <pr-forge activation id> --max-running 4
reliant trigger update <pr-forge activation id> --max-running 0   # back to the workflow's
```

- **A separate pool, not a nested one.** An activation that sets any override
  counts its runs in a pool of its own: `capacity_workflow_ref` is
  `<workflow ref>#activation:<trigger id>` (`store.ActivationCapacityPool`), so
  `trigger_events` did not change, and every capacity query, the scope lock, the
  redriver's per-scope heads and the per-member held count key on it unchanged.
  Its runs never count against the workflow's shared pool or another
  activation's, and theirs never against its. An activation with no override
  stays in the shared pool exactly as before.
- **What is overridable.** The effective policy is the workflow's block (or an
  empty one when it declares none) with each set override written over it
  (`triggers.activationPolicy`), so YAML's semantics hold: `per_member` scales
  with the activation's machine pool and `max_running` caps it. `key`,
  `waiting`, `priority` and `cancel_running` always come from the workflow. A
  `max_running_per_key` override is ignored (logged on each fire) when the
  workflow has no `key`, and, when it sets `cancel_running`, unless it is 1.
  An override of `max_running` or `per_member` caps an activation whose workflow
  declares no block.
- **Toggling rescopes, never drops.** When a waiting firing's pool is no longer
  its trigger's but the project is the same (an override set or cleared, or the
  trigger now names another workflow), its fire moves every waiting firing of
  that trigger into the new pool (`store.RescopeTriggerCapacityEvents`, under
  both pools' locks in lock-key order), keeping `capacity_order`, key and
  priority, and fires on from there. A firing in a pool of another project (a
  project merge moved the trigger) still settles skipped. Firings that have not
  been fired since the change are moved by the first of them the redriver
  fires.
- **Transient over-admission.** Runs already going finish counted in the pool
  they launched in. So right after a toggle both the old and the new pool may
  run up to their caps at once; it settles as those runs end.

## Execution and release

A paused or uncertain execution retains its slot. Only a matching immutable
Temporal workflow ID / FirstRunId chain with an observed terminal status frees
capacity. The chain includes Continue-As-New, retries, resets and cron. UI/chat
status is not release evidence. An outage holds capacity; a bound chain Temporal
reports NotFound has closed and aged past retention (Temporal deletes only closed
histories), so it is released. A row that cannot be reconciled is logged and keeps
its slot; it never fails the fire, so one bad row cannot stop a scope.

Only absence waits out `core.StartAttemptBound`: a start still in flight looks
missing or superseded until it lands. A chain Temporal shows closed (terminal, or
replaced by a different current chain) is released on the next reconcile however
young its start attempt, because admitted starts reject workflow-ID reuse and no
attempt can open a second chain after it. Holding finished runs for the bound made
a queue drain one launch per five minutes (2026-10-29, release-reliant).

The launch transaction atomically claims capacity and creates the chat. A
Temporal memo carries the event ID to recover an accepted start whose binding
reply was lost; admitted launches reject duplicate workflow-ID reuse. Queued
intents expire after the same 24h give-up as any undelivered event (a queue that
never drains surfaces as failed events); a launched start awaiting its binding is
still redriven. Existing redrive
retries pending work, including scheduled intents and missing launch bindings.

No PR-specific subjects, verdicts, author registries or review tables are used.

## Verification and remaining acceptance

- Canonical pinned forge generation passed; whole-tree validation was skipped,
  with affected packages compiled by scoped tests instead.
- Scoped short tests passed for triggers, launch, store, workersetup, YAML and
  workflow validation.
- A real Firer → Launcher → PostgreSQL fixture proves queue order, a strict
  one-run cap, post-accept binding recovery and terminal-only release. It passed
  three repeats. Temporal transport is deterministic in this fixture, not a
  live-server proof.
- Store tests cover concurrent workers, transaction rollback, acknowledged
  claim retries, paused/deleted chats and wrong-chain release refusal.
- Boundary tests reject running, continued, missing/mismatched chain and API
  outage as release evidence.
- A real Temporal dev-server test passed: an actual Continue-As-New successor
  keeps the initial execution's slot, then a matching terminal successor releases
  it. That test uses a deterministic storage boundary; the separate FIFO launch
  test uses real PostgreSQL.
- Scoped convention and migration-safety lint passed.

## Fenced operator recovery (not an automatic expiry)

If a start is permanently unverifiable (unbound, with an uncertain root), capacity
stays occupied. Never release merely because time elapsed or the UI says done.
An authorized operator must first fence launch retries (the root must no longer
be PENDING), terminate/verify absence of the external execution, and record
that evidence. `ReleaseTriggerCapacityByOperator` requires actor and note,
conditionally releases one launched unreleased row with a non-pending/missing
root AND a durable start-attempt stamp older than `core.StartAttemptBound`
(currently five minutes). Both checks are part of the UPDATE, not just a prior
operator observation. It emits a warning with the actor. It does not perform
the external fence for the operator.

Operator ordering is mandatory: FIRST wait until the database reports the
last attempt older than `core.StartAttemptBound`; THEN fence/terminate and
Describe the external execution; FINALLY run the guarded UPDATE using that
same observed stamp. If any retry changes the stamp, repeat verification.

Equivalent audited SQL AFTER that ordering and external fencing/verification:

```sql
UPDATE trigger_events event
SET capacity_released = true, capacity_released_at = now(),
    capacity_release_reason = 'operator:<actor>:<external-fence-evidence>'
WHERE event.id = '<event-id>' AND event.capacity_order IS NOT NULL
  AND event.outcome = 'launched' AND NOT event.capacity_released
  AND event.capacity_workflow_id IS NOT NULL
  -- Must match core.StartAttemptBound; never remove this in-flight fence.
  AND event.capacity_start_attempt_at < now() - interval '5 minutes'
  AND event.capacity_start_attempt_at = '<observed-aged-stamp>'::timestamptz
  AND NOT EXISTS (SELECT 1 FROM workflows root
                  WHERE root.id = event.capacity_workflow_id AND root.state = 1);
```

Automatic unbound-start recovery uses the same durable root fence, then a
SECOND Temporal Describe before releasing a still-absent start. A late accepted
execution retains its slot and is memo-bound on a later pass. A pending retry
that wins the failed-start CAS prevents release. Namespace/transport errors
never count as absence.

Shipped in #1734; the expiry, NotFound and per-row fixes followed the 2026-10-28
audit (research/2026-10-28-audit-reliant.md B1/B2).
