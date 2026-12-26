# Machine pools

Status: Stage 1 (placement, pool-scaled concurrency) merged in reliant (#1915); Stage 7 control-plane half in review (control-plane#1689).
Stages 2–4 are designed here and not built. Owner requests 2026-10-30 16:22Z,
17:26Z (no dedicated nodes) and 17:27Z (concurrency follows the pool).

## Why

Every PR-pipeline trigger (pr-review, pr-disarm, cp-merge, sync-checkouts,
release-forge/-reliant/-cp, prod-fix-forward) names ONE machine, `cicd`
(e164d47d, 2xl). When its kata VM dies (5+ times on 2026-10-29/30, last exit
255 at 16:11Z) every in-flight review, gate and release dies with it, and every
later event queues behind a machine that is not there. A trigger can name only
one daemon (`triggers.daemon_id`), and `launch` pins the run to it.

A **machine pool** is a named set of the owner's machines. A trigger targets
the pool instead of one machine. Each launch is placed on one member and stays
there. A dead member takes only its own runs with it, and the next event lands
on a live member.

## Scope: placement only, no infrastructure dedication

Pool members are **ordinary machines**. Kubernetes schedules them on their
pinned requests = limits (cp #1591/#1603), and the cluster autoscaler adds
nodes. A pool adds no node affinity, taints, anti-affinity or node pools, and
control-plane needs no change for it (owner, 17:26Z). Everything in this design
lives in reliant's launch layer: choosing a member, its load and concurrency,
and failover.

## Non-goals

- Moving a running step between machines. A step that may have run is never
  re-run anywhere (Stage 2 re-places only steps that provably never started).
- Org-owned pools. Machines (`daemons.user_id`) are user-owned, so a pool is
  owned by the user who owns its members.
- Replacing forge heavy slots. Heavy slots throttle *commands* on one machine,
  and a pool's per-member limit throttles *runs* placed on it. They compose.

## Concepts

| Term | Meaning |
|---|---|
| Pool | `machine_pools` row: owner, `name` (unique per owner), label `selector`, `min_members`/`max_members`, `member_size`, `max_runs_per_member`, `member_idle_timeout` (default 10m) |
| Member | A machine of the pool's owner whose **durable labels** contain the selector (default `pool=<name>`) |
| Machine label | `daemons.labels` (jsonb), set by the owner (`SetMachineLabels`), or declared by the daemon at start and merged in on registration (below). It persists across sleep, reconnects and re-registration. Registration and identity upserts name their columns, so they never touch it |
| Placement | The launch-time choice of one member for one run |
| Pinned run | The chat records `machine_pool_id` + `active_daemon_id` (the member). The run's catalog pin, checkouts, skills and tool calls follow `active_daemon_id`, exactly as for a single-machine trigger |

The labels a daemon reports when it connects (`toolexec.DaemonInfo.Labels`)
vanish while it sleeps. A pool must count and wake suspended members, so
membership comes from the durable column. So does routing: a workflow's
`daemon: labels:` selector matches a machine's durable labels
(`toolexec.daemonRecordMatches`), wakes a sleeping machine that carries them,
and fails closed (ErrNoDaemon, naming the labels) when no machine does — it
never falls back to an unlabelled machine.

A daemon can also **declare** durable labels when it starts, so a new box
joins a pool with no person: `reliant daemon start --label pool=pipeline
--label gate=yes` (or `RELIANT_DAEMON_LABELS`, `DaemonConfig.labels`). It
sends them on every registration as `DaemonRegister.machine_labels` (field
17, distinct from the ephemeral `labels` (9), which it also fills so a
workflow's `daemon: labels:` selector matches). The gateway merges them into
`daemons.labels` in `ConnectDaemon` and `RegisterOutboundConnection`, right
after the registration upsert, with the same guard (the caller's own row; a
row reserved for bound credentials only from a bound one):

- each declared key is set to its declared value; labels the daemon does not
  declare (the owner's, from `SetMachineLabels`) are left alone, so dropping a
  `--label` does not remove the label;
- no declared labels, or every pair already present (a reconnect), writes
  nothing; a merge that would pass 32 labels is not written;
- an invalid set is logged and skipped, never a refused connection; an old
  daemon sends nothing and an old server ignores the field.

The bootstrap file is the declaration, and the owner's sign-in token (the
daemon's credential) is the trust step. A declared merge does not apply the
pool's `member_idle_timeout` (that needs the owner's signed-in session on the
control plane); it matters only for managed members, whose labels the owner
sets, and the next pool or label write converges it.

## Data model

Migration `20261030222234_machine_pools`:

- `daemons.labels jsonb NOT NULL DEFAULT '{}'`
- `machine_pools (id, user_id, name, selector, min_members, max_members,
  member_size, max_runs_per_member, scale_up CHECK IN ('never'), …)`,
  `UNIQUE (user_id, name)`
- `chats.machine_pool_id` → pool (`ON DELETE SET NULL`), indexed with
  `active_daemon_id`. Together they record which member the pool placed
  what on (a member's pool-placed runs). A member's load counts more: every
  live run on the machine however it got there (see "Placement").
- `triggers.machine_pool_id` → pool (`ON DELETE RESTRICT`) plus
  `CHECK (machine_pool_id IS NULL OR (daemon_id IS NULL AND NOT no_machine))`.
  A trigger runs on one machine, on none, or on a pool.

The migration is backward-compatible. A release that does not know the column
sees a pool-bound trigger with no daemon, and fails it loudly ("trigger's
daemon no longer exists") instead of running it on some other machine.

Migration `20261130215301_machine_pool_priority` (reliant#4091, priority
placement):

- `machine_pools.reserved_slots`, `reserved_min_priority` (default 0): on
  every member, a run whose placement priority is below
  `reserved_min_priority` may use at most `max_runs_per_member -
  reserved_slots` slots. A CHECK requires a run limit, `reserved_slots <
  max_runs_per_member` and `reserved_min_priority >= 1` when anything is
  reserved. `PutMachinePool` keeps the stored values when a request leaves
  them unset (a client that predates them).
- `machine_pools.member_limits` (migration
  `20261225162123_machine_pool_member_limits`, default `{}`): the machines
  whose limits differ from the pool's, by daemon id: `{"<id>": {"max_runs": 2,
  "reserved_slots": 0}}`. See "Limits of one machine".
- `triggers.placement_priority` (NULL: the workflow's `placement.priority`)
  and `trigger_events.placement_priority` (the priority a firing was
  resolved to, once; a `FireTrigger` request's own is written at creation).
- `machine_pool_waiters`: the pool's queue, one row per waiting firing
  (`event:<id>`) or workflow-placed run (`run:<workflow_id>/<scope>`),
  ordered by `priority DESC, seq`.

A workflow declares its priority with `placement: {priority: <int | CEL over
trigger>}`. It is not `concurrency.priority`: that orders one workflow's own
waiting firings for its own cap; `placement.priority` orders the runs of every
workflow sharing a pool for the pool's slots, and decides which may use its
reserved slots. How placement uses all of this: "Priority and reserved slots"
below.

## Placement

`internal/machinepool`: `DecideTurn(pool, members, turn)` is the whole policy,
as a pure function (`Decide` is it for a run outside the queue). `Placer`
reads its inputs (`store.ListMachinePoolMembers`: phase, install, synced
catalog, live runs, reported CPUs, all in one query; the pool's queue,
below) and owns the in-transaction slot guard.

A member's **live runs** are every live run on the machine, however it got
there: chats on it (`active_daemon_id`) whose newest root run is live,
whether a trigger pinned them to the machine by id, this pool or another
placed them, or they were opened there, plus live run placements on it (any
pool's, or a labels placement's), counted once per chat
(`store.machineLiveRunsSQL`). Counting only the pool's own runs made a
machine busy with pinned runs look idle: on 2026-12-16 cicd, added to the PR
`pipeline` pool while it ran pinned release and main gates, took 7 PR runs at
once and went from load 30 to 192 on 48 CPUs. The read starts from the live
root workflows (`idx_workflows_state`, literal states) and probes `chats` by
key, so it costs the runs live now, not the chats the machine ever ran. The
pool's own count (`MachinePoolMember.live_runs`, `pool_live_runs`) is still
shown, and breaks ties.

A member's **cap** bounds this pool's own placements on it: the machine's
entry in `member_limits`, else `max_runs_per_member`, less the slots reserved
from the run's priority. It is never derived from CPU size. Pinned runs,
other pools and labels-only placements do not consume it. Its **load** for
ranking is machine-wide live runs divided by CPU share relative to the
largest member. Unknown CPU size uses a share of one. Ranking does not
change capacity enforcement.

Rules, in order:

1. **Eligible**: the project is installed on the member, it has not failed or
   been removed, and its catalog digest equals the pool's **expected catalog**.
   Each member passed over is reported with its reason.
2. Among eligible **connected** members with a slot free for the run's
   priority (`pool_live_runs < cap(p)` on that member; or no limit; see
   "Priority and reserved slots"), pick the least loaded, unless the runs
   ahead of it in the pool's queue are owed every slot it could use: then it
   waits its turn. Equal loads go to the member with fewer pool-placed runs,
   then to the one ranked first by a hash of the run's queue key and the
   member's id (rendezvous hashing): spread across runs, the same answer for
   the same run, and never by name (name order sent every tie to cicd).
   A member **draining for a restart** (its daemon is installing an update) is
   connected but refuses new work, so it is passed over like a full one until
   it is back, or until its daemon gives the update up and serves again.
3. Otherwise a **starting** member, in the same order. The run's preflight
   waits for it.
4. Otherwise a **suspended** member: the run is pinned to it, and the run's
   preflight wakes it (the trigger's `daemon:resume` grant is minted for every
   member).
5. Otherwise **queue**. The fire's event stays pending, with a reason such as
   `waiting for a machine in pool cicd (2 runs ahead at priority ≥ 0; a: full (3/3 runs); b: disconnected)`,
   and keeps its place in the pool's queue. The redriver fires it again when a
   slot is free for it (the pool wake), as well as on its own redrive, and
   expires it after 24 hours.

A machine's phase is computed exactly as a trigger's `machine_state`
(attachment lease, then lifecycle), so a pool and a trigger never disagree
about a machine.

### Catalog consistency: fail closed

Each member keeps its own synced catalog (`project_machine_catalogs`, #1841),
and a run reads only its own machine's catalog (#1859). `CatalogDigest` hashes
each synced workflow's and preset's identity and content hash, sorted, so file
order and push time don't affect it.

- The **expected catalog** is the digest held by the most members that could
  run work. It is decided by majority, not
  by newest: a member that slept through merges pushes its stale catalog on
  reconnect and becomes the *newest*, so newest-wins would let one stale
  machine evict every current one.
- **A tie** (always the case for two members that differ) goes to a catalog
  synced from clean checkouts over one from uncommitted `.reliant` changes, then
  to the files that appeared last (`project_machine_catalogs.catalog_changed_at`,
  moved only when a workflow's or preset's content changes). Uploading the same
  files again never wins a tie, so a member whose sync is stuck does not evict
  the current one. A row with no such time reads its last push instead. A
  machine moved back to older files does win a tie until it syncs again.
- A member with a different digest, or one that has never synced the project,
  is **ineligible**. If no eligible member is free, the run waits. It never
  runs on a member with a different catalog.

**Every read about a pool trigger's run uses the agreed catalog.** A
pool-bound trigger has no machine of its own, so before placement the fire
binds it to a member holding the agreed catalog (`bindPoolCatalog`,
`machinepool.AgreedCatalog`). The declaration, filter, dedupe key, inputs,
prompt and concurrency policy are all read from that machine's catalog, never
from the project's union (which whichever machine pushed last decides). The
intake, both fire paths, the replay preview and activation validation do this.
If a push moves the agreed catalog between that read and placement, the fire
waits and is redriven rather than launching on decisions read from a catalog
the run would not execute. A pool none of whose members has synced the project
waits too.

`sync-checkouts` has to cover every member (Stage 4). Until then a member that
missed a merge is ineligible until it catches up. That is safe, but it reduces
capacity.

### Slots and races

`live_runs` counts the chats with `machine_pool_id = pool` and
`active_daemon_id = member` whose newest root run is live (pending, active,
paused). It is read twice: once to choose, and once inside the launch
transaction (`Spec.Guard`, `SlotGuardFor`) after `SELECT … FOR UPDATE` on the
pool row. If a concurrent launch took the last slot, the guard declines `pool
member busy`, and the fire re-places, up to 3 times.

The queue's gate is checked the same way: once to choose, and authoritatively
inside the guard, under the pool's row lock, against the queue and the members
as they are then. A run the gate turns away there waits (its reason starts
with `waiting for a machine in pool`); one it admits is taken out of the queue
in the same transaction that places it. The pool's lock is taken before the
workflow-capacity lock (`composeGuards(SlotGuardFor, capacity)`), as before:
never the other way round, or a mixed-version fleet could deadlock.

A resumed fire (its event already launched) is **never re-placed**. The chat
exists and is pinned to its member, and moving it would split the run from its
checkout.

## Disk

A run may ask for free disk on its member: its workflow's
`placement.min_free_disk` and `placement.disk_per_run` (owner, 2026-12-22;
`internal/machinepool/disk.go`). It came from the `pr` workflow: its own
100 GiB floor refused every run on a full build box, which left that box idle,
so least-loaded placement kept choosing it while another member had room.

- **Room** is the free space of the volume holding the machine's home and
  worktrees, as its daemon last reported it (`daemons.storage_state`), less the
  `disk_per_run` of the live runs any pool placed there. A member takes the run
  when that is at least `min_free_disk`. The machine-wide pressure bit is not
  used: it asserts at 75% used, which on a large disk is still room for many
  runs.
- **Unknown is not full.** A report older than `DiskReportMaxAge` (15 minutes),
  or none, passes no member over. So a long-suspended member is woken, and
  judged once it has reported.
- **`disk_per_run` is recorded, not computed**: on the launch event
  (`trigger_events.placement_disk_per_run`) or the run's placement
  (`run_machine_placements.disk_per_run`), in the transaction that takes the
  slot. The slot guard reads the room again under a lock of the machine's own
  (`LockMachineDisk`, taken after the pool's row lock): a machine can be in
  several pools, whose row locks do not exclude each other. So concurrent
  launches cannot count on the same space. A run's whole share is
  kept until it ends, on top of what it has written: conservative on purpose.
- **The queue** (below) carries each waiter's need
  (`machine_pool_waiters.min_free_disk`, `disk_per_run`), so a run waiting for
  disk is owed no slot on a member that lacks it and holds nobody back. When
  any of them asks for disk the slots are no longer alike, so a run is placed
  only on a member the runs ahead leave it (`leftFor`), not on the least
  loaded one if that is the only one a run ahead can use. The guard checks
  that too.
- **Never.** When every member's disk is known and smaller than
  `min_free_disk`, the firing fails with that reason instead of waiting out its
  24 hours.
- A run that asks for none is placed exactly as before, and no disk is read.
- The merge queue's gate and build jobs choose their member through
  `MembersOf`, and ask for no disk.

## Priority and reserved slots

reliant#4091 (owner decision 2026-11-30). A pool with `max_runs_per_member > 0`
is a shared resource that runs of many workflows wait for. Before the queue,
nothing ordered them across workflows: whoever was fired again first after a
slot freed took it. On 2026-11-30 control-plane's main-red-fix waited 19
minutes behind pr review runs on pool `pipeline` (one member, 10 slots): its
pending firing was a capacity head (`concurrency: {per_member: 4, max_running:
8}`), which the redriver fires again only when its own workflow frees a slot
or every 5 minutes (`CapacityHeadRedriveInterval`), while `pr`'s head was
fired again in the same pass that freed the pool slot, and took it each time.

### Placement priority

An int32, higher first, default 0, resolved **once** per firing or run and
recorded:

- A trigger firing (path A): the event's own (`FireTrigger`'s
  `placement_priority`, recorded at creation), else the activation's
  (`triggers.placement_priority`), else the workflow's `placement.priority` (an
  integer, or a CEL expression over the same `trigger` root as
  `concurrency.priority`; one that does not evaluate logs and is 0), else 0.
  Recorded in `trigger_events.placement_priority` the first time the fire
  needs it (`triggers.placementPriority`).
- A workflow's `daemon: {pool: …}` (path B, `PlaceRunOnMachinePool`): the
  priority recorded on the firing that launched its chat, else the workflow's
  `placement.priority` when it is an integer literal
  (`PlaceRunInput.Priority`; a CEL expression is over `trigger` and only a
  firing can evaluate it), else 0.

### Reserved slots

A pool's `reserved_slots` R and `reserved_min_priority` P (see "Data model"):
`Pool.MemberCap(m, p)` is `max_runs_per_member - R` for a declared priority
below P, and `max_runs_per_member` otherwise. R = 0 is the rule before the
queue.

### Limits of one machine

A pool can hold machines of different sizes. `member_limits` gives a machine
its own `max_runs`, and optionally its own `reserved_slots`, in place of the
pool's; P stays the pool's. `core.MachinePool.LimitsOn(id)` resolves both, and
every reader goes through it: placement and the queue's gate (`limitsOn`), and
the merge queue's gate and build jobs.

- **Explicit, not derived.** #4637 first scaled the cap by a member's reported
  CPUs, and its review restored the uniform cap before it merged. This does not
  bring the scaling back: the owner writes an entry for one machine, a machine
  without one keeps the pool's values, and CPU size still only weighs load.
- **By machine id**, not by label or name: a renamed machine keeps its limit. An
  entry may name a machine that is not a member yet, so its limit holds from
  its first run. A machine that leaves the pool keeps its entry.
- **The pool needs a `max_runs_per_member`**: it is what makes a pool count
  slots and keep a queue.
- **Every machine keeps a slot for every run**: `max_runs >= 1`, and the
  reserved slots that apply on the machine are below it. A pool that reserves 2
  slots therefore needs `reserved_slots` set on an entry with `max_runs: 2`.
  `max_runs: 0` is refused; to keep runs off a machine, take its label away.
- **Presence**: `PutMachinePool` without `member_limits` keeps the stored
  entries, with it replaces them all, and with an empty message clears them.
- `concurrency.per_member` is unchanged: K for each member that can take work,
  whatever its own limit.

### The queue

`machine_pool_waiters`, one row per waiting run: `event:<trigger_event_id>`
or `run:<workflow_id>/<scope>`. A placement that waits (Queue, Wake, or turned
away by the gate) **enrolls**: an upsert that keeps its `seq` and
`enqueued_at` and refreshes `last_seen_at` and its priority. It is
**dequeued** in the transaction that places it.

- **Order**: effective priority (declared priority + one for every
  `PriorityAgingInterval`, 15 minutes, waited) highest first, then `seq`.
  Aging orders the queue only; reserved slots go by the declared priority.
- **Gate** (`Admits`): the free slots of the members that can take a run now
  (eligible, connected, verified) are handed to the counted waiters ahead, in
  order, each taking one it may use (a reserved one first when it may); the
  run may take a slot only if one it may use is left, and its member has room
  under `cap(p)`. A run not in the queue yet (a first fire) is behind every
  waiter. With no waiter and no reservation this is placement as before.
- **Who waits**: a firing whose event is still pending and whose trigger still
  places on the pool; a run whose workflows row is live and has no placement
  at its scope. Anything else holds no place, whatever its row says, and the
  redriver deletes it.
- **Who counts** for the gate: a waiter that asked within `WaiterTTL` (15
  minutes). A pending firing is fired again at least every
  `CapacityHeadRedriveInterval` (a capped head) or every pass (an uncapped
  one), and a waiting run asks at least every 5 minutes, so a live waiter
  stays counted; one that stopped asking stops holding others back, but keeps
  its place for 24 hours. The pool wake treats every pending firing as queued
  whatever its `last_seen_at`, so a head never drops out of the queue while
  its event is pending.
- **Capped firings**: a firing whose workflow declares `concurrency` enrolls
  only while its own scope admits it next (`NextAdmissibleTriggerCapacityEvent`
  is this event): one held by its workflow's cap never holds back other
  workflows. A fire that declines for workflow capacity is dequeued.

### Waking

- **Pool wake** (the redriver, every pass, before the stale-event redrive and
  independent of `CapacityHeadRedriveInterval`): for each pool a firing waits
  for, hand its free slots to the queue in order (`Placer.Wakeable`) and fire
  again the firings that get one. This is the fix for the 19 minutes: a
  pool-waiting capacity head is fired as soon as the pool has room for it.
- **Hand-off**: a fire the gate turns away fires the firings now owed a slot
  (`handPoolTurn`), as `capacityWake.wakeNext` does within a workflow's scope.
  So does a fire its workflow's capacity turns away after it passed the pool's
  guard.
- Runs waiting for a pool (path B) are not woken: they ask again on their own
  timer, at most `placeRunWaitMax` (5 minutes) apart. A freed slot may sit up
  to that long for a high-priority run of this kind; the gate still keeps it
  from lower runs that arrive meanwhile.

### Starvation bounds

- Aging: a run that has waited W outranks every newer arrival below
  `p + W/15m`.
- Dead waiters (settled firing, ended or placed run, silent past `WaiterTTL`)
  never block anyone.
- The 24-hour expiry of a pending firing, and of a run's wait, still applies.
- Reserved slots keep room for high-priority runs on every member.
- A running run is never preempted.

### Rolling deploys

A worker older than the queue ignores the table: it places without the gate
and the reservation, as before. While both run, an old worker can take a slot
a waiter was owed; the next pass of a new one restores the order. Nothing is
lost either way.

### Visibility

`ListMachinePools` returns each pool's `reserved_slots`,
`reserved_min_priority` and `waiting`: the counted waiters in order, with
position, priority, effective priority, `enqueued_at`, and the firing (event,
trigger) or run (workflow id, scope), the workflow's name and the chat. A
waiting firing's `outcome_detail` carries its reason, with its place.

## Concurrency follows the pool

`concurrency:` on a workflow (trigger admission, execution-bound,
`internal/triggers/capacity.go`) now takes either field, or both:

```yaml
concurrency:
  per_member: 3      # 3 runs for each member of the trigger's pool that can take work
  max_running: 12    # optional ceiling over the scaled cap
```

`capacityLimit` resolves it per fire:

- `max_running` alone: a fixed cap, as before.
- `per_member: K` on a pool-bound trigger: **K × eligible members** (installed,
  on the pool's catalog, not failed or removed, any of connected, starting or
  suspended). Adding a member raises throughput with no workflow edit.
- A member that drops out (dies, drifts) still counts for the slots **this
  workflow's** runs hold there (at most K): admitted, launched, unreleased
  capacity records in this trigger's admission scope whose chat the pool
  placed on that member (`CountTriggerCapacityHeldByMember`). Those runs keep
  their slot until they end, and charging them to the healthy members would
  starve the pool exactly when it has lost a machine. Other workflows' runs on
  the dead member hold none of this workflow's slots and add nothing.
- `per_member` on a single-machine or no-machine trigger is a pool of one: K.
- With both fields set, `max_running` caps the scaled value.
- A pool with no eligible member and nothing running allows 0, so fires wait
  instead of launching onto nothing.

Two limits apply, and they do different jobs:

| Limit | Scope | Role |
|---|---|---|
| `concurrency.per_member` (workflow) | one workflow, across the pool | how many reviews the pipeline runs at once |
| `max_runs_per_member`, or the machine's entry in `member_limits` (pool) | the runs this pool placed on one member | protects one machine from all of the pool's workflows together |

### Recommended values for a 2xl member (30 vCPU / 64 GiB)

- **pr-review / pr-fix: `per_member: 4`.** A review is mostly LLM wall time. It
  reads the diff and runs `git`/`gh`/`rg`, never builds, and averages well
  under 1 core and about 1–2 GiB. Today 6 reviews share `cicd` with gates, so 4
  per member keeps the current total at 2 members (8 ≥ 6) and leaves room for
  gates. Raise it to 6 once one pooled week shows member CPU under 50%.
- **Gates (cp-merge, release-*): `max_running: 1` per repository, unchanged.**
  These are serialized by design (one merge batch, one release cut at a time),
  not by CPU, so they stay fixed and do not use `per_member`. On the machine,
  one `task ci` saturates a 2xl's heavy slots (min(30/2, 64/8) = 8, and a gate
  holds most of them). Plan for **1 gate per member** and let heavy slots queue
  the rest.
- **Pool `max_runs_per_member: 6`**: 4 reviews + 1 gate + 1 release/sync. That
  makes it the backstop for the case where several workflows land on one member
  at once.

## Targeting a pool

- **Trigger**: `TriggerDefinition.machine_pool_id`, exclusive with `daemon_id`
  and `no_machine` (handler validation + DB CHECK). `EnableWorkflowRequest`
  and `WorkflowTriggerOverride` carry it too. The firer places the run, and
  `launch.Spec.MachinePool` records the pool on the chat.
- **Run input**: `machine_pool = {id, name, member, members: [{id, name,
  state}]}`, runtime-injected like `session_daemon_id`. A workflow loops over
  members with a node-level `daemon: {id: …}`, which is how sync-checkouts will
  reach every member (Stage 4).

## API, agents and UI

- `DaemonRegistryService.SetMachineLabels`, `ListMachinePools` (members with
  state and live runs, plus warnings for a pool with no members or fewer than
  `min_members`), `PutMachinePool`, `DeleteMachinePool` (refused while a
  trigger uses the pool).
- **The three writes need a person** (owning the machine or pool is not
  enough: every credential of the owner owns them, a machine's own daemon
  credential included, and a compromised box must not pull pool work toward
  itself or strip others out of their pools). The handlers admit what
  `auth.RequirePersonOrApprovedCard` does: an app session, a self-host shared
  key, or the worker's write for an agent call a person approved on its card
  (`auth.WithApprovedCard`, set by the tool after the approved hash matched),
  or that the owner's approvals setting `never` lets run without one
  (`auth.WithStandingApproval`; chats only, raised to the org's floor).
  **Deprecated, kept for v1:** the user's own access token that no machine
  holds (the CLI login, an API token) is still admitted, and each use is
  logged as deprecated, because `reliant machine label` and `machine pool
  put|rm` shipped in v1.23.0 writing with the CLI login. Its removal waits
  for the next major. Daemon credentials (any machine-bound token), OAuth
  clients and an unclassified context are refused with reason
  `person_required`. A daemon's
  connect-time labels (below) do not go through them: the registration
  merges them into the machine that connected, and only that one.
- CLI: `reliant machine label <machine> k=v… [--replace] [--remove k…]`
  (merges by default), `reliant machine pool put|ls|rm` (`put` overlays only
  the flags passed onto the stored pool). The writes with the CLI login are
  deprecated (above) but work; an agent's shell is refused them in the CLI.
- `DaemonInfo.labels`, `Trigger.machine_pool_id`/`machine_pool_name`
  (`machine_state` is `pool`). A pooled run's member is its chat's
  `active_daemon_id`; exposing `chats.machine_pool_id` on `Chat` needs the
  `chats_with_activity` view to carry it (Stage 3).
- `list_machines` shows each machine's labels, its pools and the live runs each
  pool placed on it. `manage_machine` on an unattended pool run acts on the
  member its chat is pinned to.
- UI rendering of the pool and member in the Runs list, the chat header and the
  trigger view is open (Stage 3): the fields exist, the components don't use
  them yet.

## Failure handling (Stage 2, after #1889)

#1889 makes a step whose command *provably never reached* its machine
(`NotDispatched`) wait up to 30 minutes for that machine, then end the run as
`RunStepMachineUnavailable`. For a pooled run, waiting is the wrong answer when
another member is idle:

1. On `NotDispatched`, if the member is `failed`/`removed` or has not
   reconnected after a 2-minute grace, the step asks the placer for another
   member. This runs as an activity, so the choice is recorded in history.
2. If one is found, the workflow (behind `workflow.GetVersion("pool-replace")`)
   swaps its run selector, re-pins the chat, records a `machine_replaced` run
   event (old, new, step), and re-dispatches **only that step**.
3. A step whose outcome is unknown (`RunStepOutcomeUnknown`) is **never**
   re-placed. It follows #1889's path, which ends the run and frees its slot.
4. A run in a branch worktree owned by the dead member cannot move, because its
   files exist nowhere else. Pool workflows that should survive a member's
   death run in the main checkout, or create their worktree in a re-placeable
   step.

Test: the fake three-member pool. Member B dies after step 1 of 3. Step 2 is
re-placed onto A or C, step 1 is not re-sent, and an ambiguous step is not
re-sent. Stage 1 already covers the placement half
(`TestPlacement_MemberDiesMidRun`, `TestLaunchOnPool_MemberDiesMidRun`): with B
down, every new run lands on A or C, B's run keeps its pin and its capacity
slot, and B is used again once it is back and current.

## Scale-up with owner approval (Stage 5)

Creating a managed machine bills the owner, so it never happens silently.
`scale_up` admits only `never` today. Adding `ask` means: a full pool below
`max_members` raises one Inbox approval ("Pool cicd is full: add a 2xl member
at $X/h?"), priced from the control plane's catalog. Approval creates the
machine through `CreateDaemon` with the pool label, and queued events redrive
onto it once it syncs. There is no `auto` mode without a standing, priced
approval.

## Stages

| Stage | Content | State |
|---|---|---|
| 1 | labels, pools, placement, catalog check, queue/wake, trigger + launch, pool-scaled concurrency, API, `list_machines` | merged (#1915) |
| 2 | re-place never-started steps on member death | unblocked (#1889 merged) |
| 3 | UI: pool · member in Runs, chat header, trigger view; pool settings page | next |
| 4 | sync-checkouts loops `inputs.machine_pool.members`; 10-minute schedule | with the migration |
| 5 | scale-up via Inbox approval | when wanted |
| 6 | PR pipeline onto pool `cicd` | needs owner approval for machines |
| 7 | ephemeral members (`disk: ephemeral`, generic ephemeral volume, remote caches, wake-and-wait) | merged: disk mode (control-plane#1689), idle timeout on UpdateDaemon (control-plane#1697), wake-then-place (#1959), checkout restore (#1963), member idle timeout (this PR). Not started: warm caches |

## What a member costs asleep vs running

Verified 2026-10-30 against the workspace operator and prod:

- **Suspend deletes the pod and keeps the PVC** (`reconcileSuspended`,
  control-plane `internal/operators/workspace/workspace_controller.go`).
  A 2xl requests a whole n2-standard-32 kata node, and the daemon cluster runs
  the `OPTIMIZE_UTILIZATION` autoscaler profile (`deploy/kcl/lib/kata_pool.k`),
  so the emptied node and its boot disk are removed within minutes. What
  remains is the persistent disk.
- `cicd`'s disk is `pvc-17ebc5d1…`: **pd-balanced, 420 GB** (`gcloud compute
  disks describe`). pd-balanced costs $0.10/GiB-month in GCP
  (`internal/plansconfig/pricing.yaml`).
- A member auto-suspends after **30 minutes idle** (the default
  `idle_timeout`, max 4h). Every wake therefore pays for at least 30 minutes
  of compute after its last job.

GCP cost, which is what the PR pipeline costs us (list price in brackets):

| Size | Running | Asleep, persistent disk | Asleep, ephemeral disk |
|---|---|---|---|
| 2xl (30 vCPU / 64 GiB, 420 GiB disk) | $1.65/h compute + $0.06/h disk ≈ **$1.71/h** [$2.08/h] | **$42/month** ($0.06/h) [$105/month above the plan allowance] | **$0** |
| xl (15 vCPU / 32 GiB, 260 GiB disk) | $0.82/h + $0.04/h ≈ **$0.86/h** [$1.04/h] | **$26/month** | **$0** |

Sleeping is cheap either way. Disk is about 4% of a running member's cost. The
bigger idle lever is `idle_timeout`: 30 minutes of an awake, unused 2xl costs
$0.85, the same as about 14 hours of its sleeping disk. So a pool carries
`member_idle_timeout`, **10m by default**, and every member it creates or
adopts is set to it (the machine default stays 30m for interactive boxes).
Writing a pool (`PutMachinePool`) sets every managed member's idle timeout
at the control plane (`UpdateDaemon idle_timeout`, control-plane#1697, which
applies to a running machine at once), and labelling a machine into a pool
(`SetMachineLabels`) sets that machine's. A machine in several pools takes
the shortest; a machine leaving every pool keeps the timeout it has.

## Ephemeral members (Stage 7)

A CI member keeps nothing a run needs across sleeps: every run starts from
origin/main and makes its own worktree. Its disk can therefore live and die
with its pod.

**Per-pool setting `disk: persistent | ephemeral`**, defaulting to
`ephemeral` for a pool whose members are created for CI. It applies to members
the pool creates (scale-up), and the owner sets it when creating a member by
hand. `default` and other interactive dev boxes stay `persistent`: their local
worktrees and uncommitted work are the point.

### Mechanism (control-plane, workspace operator)

- `CreateDaemon` takes `disk_mode: EPHEMERAL`, which the Workspace CR carries.
- The pod mounts a **generic ephemeral volume**
  (`volumes[].ephemeral.volumeClaimTemplate`, `workspace-ssd`, the size's
  `disk_gib`, `volumeMode: Block`) instead of the named disk PVC. Kubernetes
  creates it with the pod and deletes it with the pod, so suspend leaves
  nothing to bill. Under kata it is the same virtio-blk device the docker-tier
  disk is today, formatted and mounted by the same entrypoint. This is no new
  infrastructure: same StorageClass, same nodes, same scheduling (owner,
  17:26Z).

### Why not emptyDir (owner, 20:52Z)

Measured 2026-10-30 on a kata-qemu std node in prod-daemon-v2, workspace-base
image, 4 vCPU, two rounds, then deleted (namespace `mp-disk-bench`; its PV and
GCE disk are gone). Under this cluster's kata-qemu an emptyDir reaches the
guest over **virtio-fs** (`none on /bench/emptydir type virtiofs`); the
ephemeral PVC is a **virtio-blk** device formatted ext4 in the guest.

| Workload (GOROOT tree, 15.7k files) | emptyDir (virtio-fs) | ephemeral PVC (virtio-blk) | |
|---|---|---|---|
| untar | 21–23 s | 10–11 s | 2.1× slower |
| `git add -A && commit` | 23–24 s | 4.0 s | 6× |
| `go build std`, cold cache | 51–52 s | 35 s | 1.5× |
| `go build std`, warm cache (no-op) | 2.5 s | 0.32 s | 8× |
| `git status` | 0.8 s | 0.06 s | 13× |
| `rm -rf` the tree | 5.7 s | 0.39 s | 15× |
| 1 GiB sequential write + fsync | 7–9 s | 7–9 s | same |

Git and Go builds are metadata-heavy, which is exactly where virtio-fs loses.
The workspace operator already moved the data path off virtio-fs after it
exhausted virtiofsd's file descriptors on 2026-10-09
(`internal/operators/workspace/workspace_disk.go`); an emptyDir data disk
would reintroduce both problems.

- **emptyDir on the boot disk**: virtio-fs speeds above, plus every kata
  max-tier node's boot disk (100 GB pd-balanced today) grows to ~500 GB,
  interactive machines' nodes included. Rejected.
- **emptyDir on local NVMe SSD**: $0.08/GiB-month (GCP SKU "SSD backed Local
  Storage", us-central1) ≈ $0.04/h per 375 GiB device while the node exists,
  so cheap. But node ephemeral storage still reaches the guest as an emptyDir,
  over virtio-fs; using it as a block device in the guest needs a local-PV
  provisioner and a node pool with local SSDs: new infrastructure, which the
  owner ruled out. Rejected.
- **Generic ephemeral PVC**: block-device speed (today's), $0 asleep. Its cost
  is provisioning and attaching on wake: about **15 s** measured (provisioned
  in 1 s, attached 6 s later, mapped 6 s after that), against **~3.5 min** for
  the autoscaler to add the node that every wake already waits for. **Chosen.**
- Three things that assume a persistent disk must learn the mode
  (control-plane#1689):
  1. `volume_presence` skips ephemeral workspaces, so an absent disk is
     never marked *missing → Failed*.
  2. The storage meter needs no change. The claim carries the workspace
     labels, so it bills while the pod runs; after suspend there is no Bound
     claim, so the state is StateNone.
  3. `GrowDaemonDisk` refuses an ephemeral disk (FailedPrecondition): it is
     recreated at the tier's size on every wake, and a CI member that needs
     more disk should be a larger size.
- The same PR fixes `idle_timeout` never reaching the operator (every
  machine slept after 30m whatever it asked for), so `idle_timeout: "10m"` on
  a member now takes effect.

### Warm state without a disk

| State | Source on wake | Est. time |
|---|---|---|
| Node + kata pod | autoscaler adds an n2-standard-32, image streaming | 2–4 min (same as a persistent wake today) |
| Checkouts (reliant, control-plane, forge) | blobless clone (`--filter=blob:none`) seeded from a git bundle in a GCS cache bucket, refreshed by sync-checkouts, then fetched to origin/main | 0.5–1 min (2–3 min straight from GitHub) |
| Go modules | GOMODCACHE tarball in the cache bucket, keyed by the go.sum hash (about 1.5–2 GB for the three repos) | ~0.5 min (1–2 min from proxy.golang.org) |
| Go build cache | `GOCACHEPROG` backed by the shared bucket; first-build hits stream in on demand | first gate +1–2 min vs a warm disk (10+ min fully cold) |
| forge, task, buf, linters | baked into the workspace image | 0 |

**Cold start after wake: about 5–8 minutes**, against 3–5 for a persistent
member. These are estimates; measure on the first ephemeral member before
committing pr-review latency to them. A review mostly waits on the LLM, so it
barely notices. A gate pays the first-build cost once per wake.

### Placement changes

- **Wake, then place (implemented, for every member).** A run is never
  pinned to a member that is not up. A `Wake` decision wakes the member
  (`WakeForRun`, the trigger owner's door) and leaves the event pending with
  "waking <member>"; a starting member is waited for, not pinned to, and no
  second member is woken beside it. A connected member takes runs only once
  its checkout was seen on its disk since that connection:
  `project_daemons.verified_at >= daemon_attachment.attached_at`, stamped by
  every clone and by the connect-time reconcile that finds the path. This
  needs no knowledge of the disk mode: an ephemeral member that comes up
  empty simply never verifies until its checkout is back. The redriver
  (every minute) places the event once the member is connected, verified and
  on the pool's catalog. Persistent members pay at most one redrive interval
  for it.
- **No drift.** A woken ephemeral member clones origin/main, so its catalog is
  always current. Persistent members are the ones that drift.
- **Scale to zero.** Members of a pool with `min_members: 0` all sleep when
  idle and cost $0. The first event after a quiet spell waits through one cold
  start; events in a burst land on the already-awake member. `min_members: 1`
  keeps one member always on, at $1.71/h ≈ $1,250/month for a 2xl, which
  buys away the first cold start. That isn't worth it for review latency.

### Recommendation for pool `cicd` (owner approved 2026-10-30 20:58Z)

New members are ephemeral 2xl, `idle_timeout: 10m` (the pool's
`member_idle_timeout`, default 10m), pool `min_members: 0`, `max_members: 3`. `cicd` itself stays persistent until the ephemeral path is
proven, then converts. Until Stage 7 ships, new members are persistent and
cost $42/month each while asleep.

## Migrating the PR pipeline (Stage 6)

1. The owner approves the members (size and $/member-hour). No node-pool change
   is needed: the autoscaler adds nodes for pinned requests.
2. `SetMachineLabels` `pool=cicd` on `cicd` and the new members.
   `PutMachinePool {name: cicd, max_runs_per_member: 6}`.
3. Land Stage 4 (sync-checkouts over members) and confirm that
   `ListMachinePools` shows every member on one catalog digest.
4. pr-review (and pr-fix): `concurrency: {per_member: 4}`. cp-merge and
   release-*: unchanged `max_running: 1`.
5. Rebind each activation: `EnableWorkflow … machine_pool_id: <cicd pool id>`.
6. Watch one review and one cp-merge place on a member other than `cicd`.
