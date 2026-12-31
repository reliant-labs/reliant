# ML remediation: the executor, recommend first

**Status:** accepted (owner, 2026-12-09 19:53Z: "I accept all 8"), the build
design for opt-in ML remediation. Decisions R1 to R8 are settled on their
recommended options, and R9, raised while building slice 2, on option (a)
(owner, 2026-12-09 21:16Z) ([Settled](#settled-owner-2026-12-09)); slices land as
their own pull requests ([section 9](#9-rollout-slices)). The direction it
builds on was already settled: decision 24
(upstream first; a small forge-rendered executor in the customer's cluster,
holding declared RBAC, does only what ties a node action to a run; the control
plane never executes remediation) and decision 32 (`recommend` is the default
when the block is declared; `act` is stated explicitly), both in
[reliant-for-ml.md §3.1](reliant-for-ml.md#31-settled-owner-2026-11-26-decisions-23-to-32).
The KCL shape and the guardrails start from
[reliant-for-ml.md §4.8](reliant-for-ml.md#48-the-declaration). The options
weighed for each decision are recorded in
[section 10](#10-owner-decisions-decided-2026-12-09).
**Date:** 2026-12-09
**Builds on:** [reliant-for-ml.md](reliant-for-ml.md) §4 (resilience), §5.1
(events), §8 (security), §11 (phase E5); [ml-mvp.md](ml-mvp.md) §3.3
(checkpoints, fencing and resume; spares and the executor deferred to E5);
[ml-workloads.md](ml-workloads.md) ("Explicitly out: automatic cordon or
drain", amended); the [ML spec](ml-spec/README.md) (02-views §3.5 and the
Fleet node page's "Cordon" actions).

## Summary

A team that declares `forge.Remediation` gets, by default, **proposals**: when
a GPU fails under a training run, the Inbox says which node, which run and
attempt it hits, what the executor would do (cordon it, let the run restart on
a hot spare) and the exact commands to do it by hand. Nothing in the cluster
changes. When the team states `mode = "act"` and grants the extra RBAC, the
same proposals are carried out by a small executor that runs in their cluster,
within a declared hourly budget, and every action is recorded with its
evidence.

The design in brief:

- **One planner, three hosts.** A pure Go package, `pkg/mlremediate`, turns
  (cluster state, findings, declared policy, budget) into a list of actions
  with deterministic ids. The control plane runs it on the inventory it already
  has, to propose (no executor needed). `forge ml remediation plan` runs it on
  the live cluster with the user's own context, read-only (the dry run). The
  executor runs it in the cluster, and in `act` carries the actions out.
- **The executor** is a forge-published image, digest-pinned in forge's KCL
  like the node agent's collector, rendered as a Deployment by the env's
  bundle. It is a `pkg/controller` (controller-runtime) manager that watches
  Nodes, Pods, JobSets, TrainJobs and Kueue Workloads, and pulls work from the
  control plane over an outbound-only connection. It never accepts a
  connection.
- **recommend vs act.** In `recommend` the executor holds read-only RBAC;
  approving a proposal records the decision and hands a person the commands.
  Execution needs `act`, which renders a second, separately named ClusterRole
  that the hub cannot bind until the owner re-runs `forge cluster connect` (or
  applies it with their own credentials). In `act`, a rule may still require a
  person's approval per action (`approve = True`), which the executor pulls.
- **Upstream does the rest.** JobSet's failure policy restarts the gang;
  Kueue and the scheduler's priority preemption put the restarted pod on a
  spare; NVSentinel or cloud auto-repair handles the node. The executor
  cordons, moves the run off the bad node, checks it came back, and records
  it.

## Settled (owner, 2026-12-09)

The owner accepted every recommendation of
[section 10](#10-owner-decisions-decided-2026-12-09) ("I accept all 8",
2026-12-09 19:53Z). The sections below describe the chosen options.

- **R1.** `forge.Remediation` attaches to `forge.MLStack` (cluster scope,
  runs selected by namespace and queue), and later also to `forge.Resilience`
  in `forge.Training`: the same type, a template's block overriding its
  cluster's for that template's runs.
- **R2.** The executor's image is forge-published, built and signed by
  forge's release, digest-pinned in `kcl/base.k` and overridable per block.
  It is forge's first runtime image in customer clusters.
- **R3.** The executor authenticates by federation: its projected
  ServiceAccount token, verified against the issuer `forge cluster connect`
  registers, exchanged for a short-lived `ml:remediate` token. A
  service-account key delivered as a Secret is the fallback for a cluster
  whose issuer cannot be registered.
- **R4.** In `recommend`, approving a proposal records the decision and hands
  over commands. Execution on approval is an `act` feature, per rule
  (`approve = True`), pulled by the executor.
- **R5.** A control-plane signal (a finding) may trigger `act`, as evidence
  the executor's own policy and budget judge, when fresher than
  `signal_max_age` and the subject is unchanged.
- **R6.** The executor's local record is annotations on the subject plus
  Kubernetes Events; no CRD.
- **R7.** At `max_actions_per_hour` the executor halts until a person resumes
  it; triggers become proposals and `MlRemediationStorm` pages.
- **R8.** `notify` names alert receivers, as `AlertRoute.receiver` does,
  routed through alerting.
- **R9** (raised while building slice 2; owner, 2026-12-09 21:16Z: option
  (a)). The control plane learns a cluster's declared policy from the env's
  bundle: forge renders the `forge.dev/ml-remediation/v1` document as a
  labelled ConfigMap (`forge.dev/component: ml-remediation`), in `recommend`
  too and with no executor, and the control-plane planner reads it from the
  bundle `DeployService.RecordBundle` records and verifies (control-plane
  `proto/services/deploy/v1/deploy.proto:989`). Skew between the recorded
  bundle and what the cluster runs is detected once the executor reports its
  policy digest (slice 3).

## 1. Where things stand today

What exists, with the file it lives in. Paths prefixed `control-plane` and
`reliant` are in those repositories; the rest are in forge.

### 1.1 Detection and findings (control-plane)

| What                                                                                     | Where                                                                                                                                                                                                                                                  | Relevance                                                                                                                                                                    |
| ---------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Xid classes `xid-drain-node`, `xid-reset-required`, `xid-rma-candidate`, `xid-app-fault` | control-plane `internal/mlfleet/fields.go:220-223`; the rule texts in `liveRules`, `internal/mlfleet/findings.go:84-95`                                                                                                                                | The triggers for a node action. Drain and RMA say "cordon"; reset says "drain the GPU's workloads"; app fault says "the workload faulted, not the GPU" and must never cordon |
| `bad-accelerator` (allocatable below capacity, or a device scored faulty)                | control-plane `internal/mlfleet/findings.go:362-401`; forge's own rule `internal/mlrecs/evaluate.go:28`                                                                                                                                                | The same trigger detectable inside the cluster, from the Node object alone                                                                                                   |
| The fix today is text only                                                               | `cordon()`, control-plane `internal/mlfleet/findings.go:324-329`                                                                                                                                                                                       | Every fix is `ML_FIX_KIND_EXPLAIN` and refuses to name a command against the current kube context, because no verified context exists. This proposal keeps that rule         |
| Findings are evaluated every 5 minutes                                                   | control-plane `internal/workers/ml_findings_evaluator/worker.go:54`; off by default, on in dev and e2e only (`ml_findings.evaluator_enabled`)                                                                                                          | Minutes, not seconds: fine for proposals and for slow rules (straggler), too slow to be the only trigger of `act`                                                            |
| Stored findings, triage, history                                                         | control-plane `internal/mlfindingstore/contract.go:8-35` (state machine), `service.go:59-66` (states)                                                                                                                                                  | `fix_proposed` is a stored state (migration `20261202185215_ml_findings.up.sql:56`, proto `ML_FINDING_STATE_FIX_PROPOSED`) that **nothing sets yet**. A proposal sets it     |
| `ml.finding.opened` / `ml.finding.resolved` activity                                     | `recordActivity`, control-plane `internal/mlfindingstore/service.go:274-300`                                                                                                                                                                           | The pattern the `ml.remediation.*` events follow: written in the same transaction, detail keys a public surface                                                              |
| A run's recovery, derived                                                                | `MlRecovery` (`remediation`, `automatic`, `cordoned_node_ids`, `hot_spare_node_id`), control-plane `proto/services/ml_early_access/v1/ml_early_access.proto:1810-1831`; filled with `automatic = false` by `internal/mltraining/assemble.go:1129-1130` | The console already has the slot for "cordoned X, swapped in spare Y, resumed from step N". The executor's reports fill it                                                   |
| Run identity                                                                             | a run is its JobSet's UID, an attempt the `jobset.sigs.k8s.io/restart-attempt` label: control-plane `internal/mltraining/assemble.go:24-30`, `:233`, `:516`                                                                                            | The executor maps a node to a run with the same keys, so both sides name the same run with no ledger table                                                                   |

### 1.2 Notification and approval

- **Alerting.** forge's `pkg/alerting` evaluates SQL rules; control-plane
  renders Alertmanager config per org with a `reliant-inapp` receiver and the
  org's own receivers (`CreateReceiver`, control-plane
  `proto/services/alerting/v1/alerting.proto:52`). In-app notifications are
  stored by the webhook (`internal/alerting/notifications.go:152`) and read by
  `ListNotifications` (`alerting.proto:136`). In KCL a route names a receiver,
  never a URL or a channel (`AlertRoute`, `kcl/schema.k:8891-8898`;
  `ALERT_BUILTIN_RECEIVERS = ["reliant-inapp", "slack"]`, `kcl/schema.k:8794`).
  The only ML alert rule is the staff-facing `MlAccessRequested`.
- **The Inbox** (reliant `proto/reliant/v1/inbox.proto:20`) lists approvals,
  questions, automation and storage items (`InboxItemKind` 1-17). **No ML item
  reaches it today**, and control-plane alert notifications are read beside it,
  not through it (reliant
  `frontends/web/src/services/controlPlane/observability/ObservabilityApiContext.tsx:152`).
  reliant-for-ml §2.1 promises ML alerts in the Inbox; this proposal is where
  remediation keeps that promise.
- **Approvals.** reliant's `ApprovalService` (`proto/reliant/v1/approval.proto:41`)
  approves workflow steps and a run's tool calls; every approval belongs to a
  chat or a run. control-plane's Changes approval (`RequestChangeApproval`) is
  a step-up check with an emailed code. Neither fits an org-level approval of a
  cluster action, but `approvals:decide` (`pkg/accesstoken/scope.go:288`) is
  the scope a person's token needs to decide one.

### 1.3 forge in the cluster

- **`forge.MLStack`** (`kcl/ml.k:333`) declares the components of one
  cluster, adopted or installed; `node_health` is one slot (`kcl/ml.k:429`).
  There is **no `forge.Training`, `forge.Resilience`, `forge.Spares`,
  checkpoint or remediation schema** yet: §4.8 is a sketch on a type that
  lands in phase E4.
- **`forge ml discover`'s tested charts** (`internal/mldiscover/tested.go:26`)
  are Kueue 0.21.0 (JobSet and TrainJob integrations, `waitForPodsReady`) and
  Kubeflow Trainer 2.4.0, which brings JobSet 0.13.0. NPD, NVSentinel and
  fake-gpu-operator are not rows.
- **`forge cluster connect`** writes only the hub's apply grant, derived from
  what the env renders: one rule per kind, `escalate` and `bind` pinned to the
  exact Role and ClusterRole names the render declares, never unpinned
  (`internal/cli/cluster_connect_scope.go:1-27`, the help text at
  `internal/cli/cluster_connect.go:120-135`). A release that adds a kind or a
  role name is Forbidden by the cluster until the owner re-runs connect.
  `--dry-run` prints the RBAC diff against the cluster and flags widening
  (`runConnectDryRun`, `internal/cli/cluster_connect.go:534`; `rbacDiff`,
  `internal/cli/cluster_connect_diff.go:150`). Namespace scope, the default,
  refuses a render with cluster-scoped kinds; `--apply-scope cluster` is an
  explicit owner choice. Units the hub does not converge
  (`bundle.hub_converges`, `bundle.applier = "forge"`) are applied by
  `forge env deploy` with the owner's own context and contribute no rules.
- **The delivery grant** (`internal/cli/cluster_connect_delivery.go:1-40`) is
  the precedent for narrowing a write RBAC cannot narrow: a
  ValidatingAdmissionPolicy matched on the exact identity, fail-closed.
- **The cluster's service-account issuer** is registered with the control
  plane by connect (`--issuer`, `internal/cli/cluster_connect_issuer.go:1-20`),
  today for the secret store's JWT login.
- **forge's in-cluster components are all upstream images**, digest-pinned in
  KCL: the node agent's collector (`OTEL_COLLECTOR_IMAGE`, `kcl/base.k:117`,
  overridable per cluster, `kcl/render.k:2659`) and Flux
  (`kcl/lib/flux.k:130-132`). **forge publishes no runtime image of its own
  into customer clusters today**; the executor would be the first.
- **`pkg/controller`** is forge's controller-runtime layer (controller-runtime
  v0.25.3): `Reconciler[T]` (`pkg/controller/reconciler.go:66`,
  `SetupWithManager` `:343`), `UpdateStatus` (`status.go:47`), `Backoff`
  (`backoff.go:27`), `IsTransient` (`transient.go:63`), predicates
  (`predicates.go:16-51`) and `controllertest`, an envtest harness
  (`controllertest/envtest.go:70`). `forge scaffold operator` builds on it.
- **`pkg/activity`**: `Event` (`pkg/activity/event.go:66`) with a caller-set
  ID making a write idempotent (`pkg/activity/store.go:104-107`), and `Record`
  for non-RPC actors (`pkg/activity/interceptor.go:421`).
- **No-GPU harnesses.** k3d with fake-gpu-operator 0.2.1 and planted kernel
  lines (`internal/cli/ml_discover_k3d_e2e_test.go:35-36`, `:98`;
  `internal/k3dkmsg`); control-plane's `e2e/ml_training` already kills a rank
  of a CPU TrainJob under Kueue and watches it resume (control-plane
  `scripts/e2e-nightly.sh:40`, `:176`). **KWOK is not used anywhere yet.**

## 2. The executor

### 2.1 What it is

A single Go binary, `forge-ml-remediator`, built from forge
(`cmd/forge-ml-remediator`) on `pkg/controller` and a controller-runtime
manager. It is rendered by the env's bundle when a `forge.Remediation` block
names a cluster, as:

- a **Deployment** with two replicas and leader election on a Lease in its
  own namespace (one acts, one waits; a lost lease never yields two actors);
- a **ConfigMap** holding the rendered policy document
  (`forge.dev/ml-remediation/v1`, [section 7.1](#71-kcl-forge)), its digest
  stamped on the pod template so a policy change rolls the Deployment;
- a **ServiceAccount** and the RBAC of
  [section 4.4](#44-rbac-declared-minimal-and-shown-before-it-is-granted);
- in `act`, a **ValidatingAdmissionPolicy** narrowing what that ServiceAccount
  may change on a Node, which Pods it may delete, and the JobSet completion
  annotations it may patch.

It holds no state that matters beyond a restart: its record of what it did is
on the cluster (annotations on the subject and Kubernetes Events,
[section 4.3](#43-idempotency-and-the-local-record)) and in the control plane.

**Why a Deployment and not a DaemonSet:** every decision it makes is about a
run that spans nodes (which run is on the node, is there a spare, did the
JobSet restart). Per-node detection is already upstream (NPD, DCGM,
NVSentinel), and the executor reads its output from the API server.

### 2.2 Where its image comes from

From forge's release, pinned the way the collector's image is pinned today,
but built by us:

- `ghcr.io/reliant-labs/forge-ml-remediator:<forge version>@sha256:<digest>`,
  built and pushed by forge's release workflow, signed and attested with the
  release, and pinned as `ML_REMEDIATOR_IMAGE` in `kcl/base.k` beside
  `OTEL_COLLECTOR_IMAGE`;
- named per declaration (`forge.RemediationExecutor.image`): that constant, a
  mirror or a private registry. Nothing falls back to the constant, so a
  forge upgrade starts no executor by itself;
- an env that names the constant moves its executor with each forge upgrade,
  and the control plane accepts every executor version of
  major 1 (its RPCs are additive).

The alternative, scaffolding the executor into the customer's project with
`forge scaffold operator` and building it in their pipeline, is
[decision R2](#10-owner-decisions-decided-2026-12-09). It gives a team the code but makes
every team the maintainer of the one component whose correctness matters most
at 3 a.m., and every fix a codemod.

### 2.3 What it watches

Two kinds of trigger, because detection splits that way, plus the run state
and approvals:

| Input                     | Source                                                                                                                                                                                                                                      | Latency                          | Used for                                                                     |
| ------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------- | ---------------------------------------------------------------------------- |
| **In-cluster signals**    | Node conditions (NPD's GPU conditions, the declared condition types), `NotReady`, allocatable below capacity for the vendor resource, taints and labels set by NVSentinel or cloud auto-repair (verify their names on the adopted versions) | seconds (an informer)            | `gpu_error`, `node_lost`; the only triggers `act` needs in slice 4           |
| **Control-plane signals** | Open findings for this cluster (`xid-drain-node`, `xid-rma-candidate`, `bad-accelerator`; later `run-stalled`, `straggler-rank`), pulled with their evidence                                                                                | minutes (the 5-minute evaluator) | Xid classes the Node object does not show (DCGM, kernel log); the slow rules |
| **Run state**             | Pods (`spec.nodeName`, owner references, JobSet labels), JobSets, TrainJobs, Jobs, Kueue Workloads                                                                                                                                          | seconds                          | Mapping a node to a run; checking a restart happened                         |
| **Approvals**             | Approved actions for this cluster, pulled                                                                                                                                                                                                   | the pull interval                | `act` rules with `approve = True`                                            |

A control-plane signal is **evidence, not a command**: the executor applies
its own declared policy and budget to it, exactly as to a node condition. The
control plane detects; the executor decides and acts. If the control plane is
unreachable, control-plane signals stop and in-cluster ones keep working.
Whether a control-plane signal may trigger `act` at all, or only proposals, is
[decision R5](#10-owner-decisions-decided-2026-12-09).

Upstream comes first. Where the stack adopts NVSentinel or the cloud repairs
nodes, the executor **never repeats their node action**: a node already
cordoned or tainted by them is recorded as `cordoned_by: <component>` and the
executor goes straight to the run-tying part (is the run off the node, did it
restart onto a spare). Draining a node is never the executor's: it deletes
only the run's own pods on the node, never anyone else's.

### 2.4 Mapping a node action to a run

The keys are the ones the control plane already derives runs from (control-plane
`internal/mltraining/assemble.go:24-30`):

1. node → the Pods bound to it (`spec.nodeName`), not terminated;
2. Pod → run: the `jobset.sigs.k8s.io/jobset-uid` label (the run id is the
   JobSet UID, `assemble.go:233`); a TrainJob is reached through the JobSet's
   owner reference; a plain Indexed Job is its own run (its UID);
3. attempt: `jobset.sigs.k8s.io/restart-attempt` on the Pods (`assemble.go:516`);
4. queue: `kueue.x-k8s.io/queue-name` and the admitted Workload.

A node hosting no run's pods gets the node action only (cordon), never a run
action. A node hosting pods of two runs produces one action per run, sharing
one cordon. A run the policy does not select (its namespace or queue is not
declared, [section 7.1](#71-kcl-forge)) is left alone, and the proposal says
so.

### 2.5 The actions

The `do` vocabulary of §4.8, with what each does on the cluster in this
design. `restart_workers`, `dump` and `rewind` are refused at render until
their slice lands (relaxing a refusal later is additive):

| Action            | On the cluster                                                                                                                                                                                                                                                                                 | Slice |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----- |
| `cordon_node`     | `spec.unschedulable = true` and the annotation `forge.dev/remediation: <action id>`. Never uncordons: a person or the cloud's repair does                                                                                                                                                      | 4     |
| `replace`         | Delete the run's pods on the bad node (short grace) so the orchestrator's failure policy restarts the gang and the scheduler places the pod elsewhere: on a Kueue spare (slice 5) or on free capacity. With tainted standby nodes, first remove the `forge.dev/spare` taint from one           | 4, 5  |
| `restart_workers` | Delete the pods of the run's current attempt, so JobSet restarts it (for a hang the failure policy cannot see)                                                                                                                                                                                 | 6     |
| `resume`          | Nothing on the cluster: checks the next attempt started (the restart-attempt label moved, pods Ready) and records the checkpoint it resumed from when the SDK reports it. A JobSet that ended `Failed` is re-launched only through a launch (§5.4, decision 28), so here it becomes a proposal | 4     |
| `dump`            | Trigger the NCCL flight-recorder dump through the mechanism the pinned PyTorch documents (verify); never `pods/exec`                                                                                                                                                                           | 6     |
| `rewind`          | A new attempt from an older checkpoint with a skipped data range; needs the ledger table and fencing (ml-mvp §3.3, decision 25)                                                                                                                                                                | 7     |

**Slice 6 as built.** `hang` fires on a fresh control-plane finding
`run-stalled` or `hang-detected`, `straggler` on `straggler-rank` (the
control plane raises them from the SDK's per-rank series: `hang-detected` from
the `ml.train.heartbeat` gauge, `straggler-rank` from each rank's step time
less its exposed communication, `ml.train.rank.step.duration`; `sdk/python`
README, "Heartbeat and stragglers"); each
names the run by `runUid` (a straggler also `rank`, `pod`, `node`), and
`after` counts from the finding's `since`. A finding that began before the
run's current attempt was created is about an earlier attempt and is not
planned. `dump` is **record-only**: PyTorch's on-demand trigger
(`TORCH_NCCL_DEBUG_INFO_PIPE_FILE`) is a named pipe inside the rank's
container, reachable only through `pods/exec` or a volume the executor does
not hold, so the executor records the request as an Event on each of the
run's pods (annotation `forge.dev/remediation-dump-request`) for a training
SDK to honour, and the ranks dump on their own NCCL timeout
(`TORCH_NCCL_DUMP_ON_TIMEOUT`). forge's Python SDK honours it:
`reliant_forge.train` polls its own pod's Events and, per request, dumps
every thread's Python stack and the NCCL flight recorder from inside the
process (writing the debug pipe itself, or
`torch._C._distributed_c10d._dump_nccl_trace()`), recorded as an
`ml.attempt.dump` log record (`sdk/python` README, "Dump requests"). The
training pod's ServiceAccount needs `events: list` in its namespace.

Restarting the whole gang on a JobSet restart is tier C's mechanism made fast
by spares, which is §4.6's tier B: the nodes are warm, images are cached and
Kueue's quota stays reserved, so the stages that cost minutes (reschedule,
provision, pull) take seconds. Tier A (in-job, no reschedule) stays the
framework's.

## 3. recommend vs act, and what approval does

### 3.1 The modes

| Mode                            | Executor                      | RBAC                                      | What a trigger produces                                                                                                        |
| ------------------------------- | ----------------------------- | ----------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------ |
| block absent, or `mode = "off"` | not rendered                  | none                                      | Findings, as today                                                                                                             |
| `recommend` (default)           | rendered, read-only; optional | observe role only                         | A **proposal**: the finding, the run it hits, the actions `act` would take, the commands to take them by hand. Nothing changes |
| `act`                           | rendered, read-write          | observe and act roles, granted explicitly | The actions, within the budget, each recorded. A rule with `approve = True` waits for a person first                           |

`recommend` works **without an executor**: the control plane runs the same
planner on its inventory and findings and writes the same proposals, so a team
can see what remediation would do before anything is installed in its
cluster. The executor in `recommend` (rendered where the block names its
image; `executor = False` says none is wanted) adds in-cluster detection in seconds
and a fresher run mapping. It is the shadow run of `act`: the team reads a
week of "the executor would have cordoned h100-a-17 and moved run llama-8b off
it" before granting anything.

### 3.2 Does approval execute?

There are two ways approving a proposal could work: through the executor (a
pull model), or by handing a person `kubectl` commands.

**(a) Approval executes through the executor (pull).** The executor polls
`PullMlRemediationWork` for approved actions on its cluster, re-checks every
precondition locally, acts, and reports. The control plane never opens a
connection into the cluster, so the property decision 24 bought (acting works
when the hub cannot reach the cluster) holds for everything but the approval
itself.

- For: one click at 3 a.m.; the multi-step actions (`replace` is cordon,
  delete pods, check the spare, check the restart) are done right every time;
  the outcome is recorded by the actor that did it.
- Against: the executor must hold write RBAC to carry it out. If that is
  allowed in `recommend`, `recommend` holds the act grant and the mode's name
  misleads; reliant-for-ml §8 says the write grant exists "only when `act` is
  declared".

**(b) Approval hands over commands.** Approving records the decision
(`ml.remediation.approved`, the finding to `fix_proposed`) and shows the exact
commands, each with an explicit `--context` the person must confirm, as
`cordon()` insists today (control-plane `internal/mlfleet/findings.go:324-329`).
The control plane then verifies by observation: the inventory shows the node
cordoned (`MlNode.cordoned`) and a new attempt, and records
`ml.remediation.applied` with `applied_by: person`.

- For: no grant and no new trust surface; works the way fixes work today.
- Against: a person runs four commands under pressure; the record depends on
  the next inventory read.

**Recommendation: (b) in `recommend`, (a) in `act`.** Execution on approval is
an `act` feature, chosen per rule: `forge.RemediationRule {approve = True}`
holds that rule's actions for a person, and the executor pulls the approval.
So a cautious team states `mode = "act"` with `approve = True` on every rule,
grants the act role, and gets one-click execution with a person in the loop; a
team that has granted nothing gets commands. This is
[decision R4](#10-owner-decisions-decided-2026-12-09).

An approval carries what it was approved against: the action id, the policy
digest and an expiry (default 30 minutes). The executor refuses an approval
that has expired, names another policy digest, or whose preconditions no
longer hold (the node recovered, the run left it, the budget is spent), and
reports `ml.remediation.failed` with reason `stale`, `config_skew` or
`budget`.

## 4. Guardrails

### 4.1 The budget: `max_actions_per_hour`

- Counted by the executor, locally, over a sliding hour, from its own record
  on the cluster (the annotations and Events of
  [section 4.3](#43-idempotency-and-the-local-record)), so it survives
  restarts and works without the control plane. One action is one `do` entry
  carried out on one subject; a proposal or a suppressed action does not
  count.
- At the cap the executor **halts**: every later trigger becomes a proposal
  marked `suppressed: budget`, `ml.remediation.suppressed` is recorded, and
  `MlRemediationStorm` pages the declared `notify` receivers. It stays halted
  until a person resumes it (`ResumeMlRemediation`, or removing the halt
  annotation from its Lease when the control plane is unreachable), not when
  the hour rolls over. Halting until a person resumes versus a rolling window
  is [decision R7](#10-owner-decisions-decided-2026-12-09).
- Two invariants the planner holds whatever the budget: it never cordons the
  last schedulable node of a pool, and never more than `max_cordoned` of a
  pool's nodes within the hour (default `"10%"`, at least one). A bad driver
  rollout makes every node look faulty at once; that is a page, not 300
  cordons.
- Default when unset: 6, the sketch's number. A declared `0` means "propose
  only" for that block.

### 4.2 The dry run

Three, each showing something different:

1. **`mode = "recommend"`** is the standing dry run: the executor plans with
   live data and records what it would do.
2. **`forge ml remediation plan <env> --context <ctx> --json`** runs the
   planner on the live cluster with the user's own context, read-only, and
   prints the actions it would take now and the RBAC each needs. Exit 0 with
   no action, 1 with actions to take, 2 when the cluster cannot be read, so a
   script can branch on it.
3. **The RBAC itself**, before anything is granted
   ([section 4.4](#44-rbac-declared-minimal-and-shown-before-it-is-granted)).

### 4.3 Idempotency and the local record

- **Deterministic action ids.** An action's id is a hash of (cluster, rule
  `on`, subject, run UID, attempt, `do` entry). The planner in the control
  plane and the one in the executor compute the same id for the same
  situation, so a proposal written by the control plane and one reported by
  the executor are one action row. The action id is the activity target and
  correlation id, **not** `Event.ID`. Each lifecycle event gets a separate
  UUIDv5 in a fixed remediation-event namespace, derived from (action id,
  lifecycle transition, occurrence id). For a transition that occurs only
  once, the occurrence id is a fixed value shared by both planners. Repeatable
  transitions (for example, a later failed execution attempt) use a distinct
  occurrence id, allocated before reporting and retained in the local Event
  for replay. Retries of the same transition occurrence reuse that tuple and
  UUID, so `pkg/activity/store.go:104-128` deduplicates only those retries;
  proposed, approved, applied and failed for one action remain separate events.
- **Check, then act, then mark.** Before an action the executor reads the
  subject; an annotation `forge.dev/remediation: <action id>` already there
  means done, and it records the outcome instead of acting again. Cordoning a
  cordoned node and deleting an already deleted pod are no-ops by nature.
- **The local record** is the annotation on the subject (Node, JobSet) and a
  Kubernetes Event (reason `ForgeRemediation`) on the Node and the JobSet, so
  `kubectl describe` shows what was done even when the control plane never
  heard of it. Reports to the control plane are buffered in memory and
  replayed after a restart from a copy of each report on an Event on the
  executor's Lease, in its own namespace. Replay reads that namespace only:
  Events in workload namespaces (and in `default`, where a Node's land) are
  writable by tenants, so a report read from one could be forged. No CRD: a CRD is a schema we would
  carry for the life of major 1, for state the cluster already holds. The CRD
  alternative is [decision R6](#10-owner-decisions-decided-2026-12-09).

### 4.4 RBAC: declared, minimal, and shown before it is granted

Two ClusterRoles with fixed names, so the connect tripwire applies to each
separately:

| Role                           | Rules                                                                                                                                                                                                  | Rendered when      |
| ------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------ |
| `forge-ml-remediation-observe` | get/list/watch: nodes, pods, events; jobsets, trainjobs, jobs; Kueue workloads, clusterqueues, localqueues. create: events. In its own namespace (a Role): leases get/create/update, its ConfigMap get | `recommend`, `act` |
| `forge-ml-remediation-act`     | nodes: patch. In each declared training namespace (a Role, not a ClusterRole): pods delete, pods/eviction create; jobsets patch (completion annotation only, constrained below)                        | `act` only         |

RBAC cannot narrow a Node patch to one field, a JobSet patch to one annotation,
or a delete to one kind of pod, so a **ValidatingAdmissionPolicy** (the delivery
grant's pattern), matched on
the executor's exact ServiceAccount username and fail-closed, admits only:

- a Node update that changes nothing but `spec.unschedulable` (false to true),
  taints whose key starts with `forge.dev/`, and annotations whose key starts
  with `forge.dev/remediation`;
- a Pod delete or eviction whose `oldObject` carries a JobSet or Job
  completion-index label;
- a JobSet update in a declared training namespace that changes only the
  `forge.dev/remediation` completion annotation to a non-empty action id.
  The spec, status, all other metadata and all other annotations must be
  unchanged. JobSet creation, deletion and status-subresource writes are not
  granted. The executor writes this annotation only after the run action
  completes, with a UID/resourceVersion precondition so a replaced JobSet
  cannot inherit the completion record.

How it is shown before it is granted, on both delivery paths:

- **Hub-converged** (the default for a connected cluster): the act role is a
  new name, so the hub's apply identity has no `escalate` or `bind` pinned to
  it, and Flux's apply is Forbidden by the customer's own API server until the
  owner re-runs `forge cluster connect`. `connect --dry-run` prints the diff;
  this proposal adds the **rules of every Role and ClusterRole the render
  declares** to that output (today it prints the apply identity's grant), so
  the owner reads exactly what the executor will hold. That re-run is the
  "explicit grant on the cluster" of §4.8. The ClusterRole makes the render
  carry a cluster-scoped kind, which the default namespace scope refuses: the
  owner either connects with `--apply-scope cluster` (already needed by a
  stack that installs Kueue or Trainer) or leaves the executor's unit out of
  `bundle.hub_converges` and applies it with `forge env deploy` and their own
  credentials. forge's refusal names both.
- **forge-applied** (`bundle.applier = "forge"`, or a unit outside
  `hub_converges`): `forge env render <env> --json` lists the roles under
  `output.ml_remediation[].rbac`, and `forge ml remediation plan` prints them.

### 4.5 Every action an activity event with evidence

| Event (activity `detail.event`) | When                                                                                |
| ------------------------------- | ----------------------------------------------------------------------------------- |
| `ml.remediation.proposed`       | a trigger met a rule in `recommend`, an `approve = True` rule, or a halted executor |
| `ml.remediation.approved`       | a person approved it (added; §5.1 lists proposed, applied and failed)               |
| `ml.remediation.declined`       | a person declined it, or it expired unapproved (added)                              |
| `ml.remediation.suppressed`     | the budget or an invariant stopped it (added)                                       |
| `ml.remediation.applied`        | the executor carried it out, or the control plane observed that a person did        |
| `ml.remediation.failed`         | it was attempted and did not take effect, or was refused as stale                   |

Each is written by the control plane when the executor reports it (actor kind
machine, the executor's identity; verb `remediate`; target kind
`ml_remediation`, id the action id) and is also an OTel log record with the
same `event.name`, so `forge ml events --follow` and the workflow triggers of
§5.3 see it. Detail keys: `rule`, `action`, `subject`, `cluster_id`, `run_id`,
`attempt`, `mode`, `outcome`, `reason`, `policy_digest`, `finding_id`,
`time_to_resume_seconds`, `evidence` (refs to the node condition, the finding,
the Kubernetes Event). Keys are only ever added.

### 4.6 When the executor and the control plane disagree

The executor's live view decides what happens on the cluster; the control
plane's view decides what is shown and alerted. Each disagreement has one
rule:

| Disagreement                                                                  | Rule                                                                                                                                                                                                                      |
| ----------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Policy: the executor runs another policy digest than the env's latest release | The executor acts on the policy it runs (the one in its cluster) and reports its digest on every pull. The control plane raises `ml-remediation-config-skew` and refuses to hand it approvals made against another digest |
| A finding says the node is bad; the node looks healthy in-cluster             | In `recommend`: propose, with both views as evidence. In `act`: the executor acts on a control-plane signal only if it is fresher than `signal_max_age` and the subject is unchanged (same node, same run attempt on it)  |
| The executor reports an action the control plane cannot see in the inventory  | After a grace window (two inventory intervals) the control plane raises `ml-remediation-unverified` on the action. It never "corrects" the cluster                                                                        |
| Budgets differ (the control plane counts more actions than the cap)           | The executor's local count is authoritative for acting. A higher control-plane count means two actors (a lost lease, a second install): `ml-remediation-duplicate-executor`, critical                                     |
| The control plane is unreachable                                              | In-cluster triggers keep acting within the budget; reports are buffered; approvals cannot arrive, so approval-gated rules wait and expire                                                                                 |
| The executor is gone (no pull for 3 intervals)                                | `ml-remediation-executor-missing` on the cluster; proposals continue from the control-plane planner                                                                                                                       |

## 5. Spares

Decision 29: low-priority **Kueue placeholder workloads** where Kueue is
adopted, **tainted standby nodes** without it. forge renders both from
`forge.Spares`; the executor does nothing to make a spare work, only consumes
and reports it.

### 5.1 Kueue placeholders

For `forge.Spares {queue = "h100-research", nodes = 2, prepull = True}`, forge
renders into the existing bundle:

- a `WorkloadPriorityClass` and a pod `PriorityClass`, both lowest, so Kueue
  admits the placeholder only in quota the runs do not need, and the scheduler
  preempts its pods for any training pod;
- a Deployment (or a Kueue-managed pod group) of `nodes` replicas in the
  queue's LocalQueue, each pod requesting a whole node's accelerators
  (`Accelerators.resource` times the pool's per-node count), with a
  `forge.dev/spare` label and anti-affinity so each holds a different node;
- with `prepull`, the run's image (and weights by digest, when declared)
  mounted on each placeholder as an **image volume**, which pulls it without
  running it (Kubernetes image volumes; verify the GA version, and fall back to
  an init container with a no-op command where the image has one).

When the executor deletes the run's pods on a bad node, the restarted pod
needs a node; the cordoned one is out, the placeholder's pod is preempted (pod
priority), and the pod binds in seconds. The Deployment re-creates the
placeholder, which stays Pending until capacity returns, so readiness is
visible as `spares_ready / spares_declared`, and `spares-depleted` fires at
zero. Two layers are involved (Kueue quota and kube-scheduler preemption), and
their interplay during a JobSet restart under `waitForPodsReady` is on
reliant-for-ml's verification list: it is proven on k3d against Kueue 0.21.0
before slice 5 ships, and the render refuses a combination the pinned Kueue
cannot honour.

Spare cost is shown as insurance, and `accel-idle` does not fire on a pod
labelled `forge.dev/spare` (reliant-for-ml §4.6).

### 5.2 Tainted standby nodes (no Kueue)

`forge.Spares {standby_selector = {...}}` names standby nodes the team keeps
tainted `forge.dev/spare=standby:NoSchedule` (forge renders nothing onto a
node: the team's node pool config sets the taint, or `forge ml discover`
proposes it). On `replace`, the executor removes the taint from one standby
(the admission policy allows a `forge.dev/` taint) before deleting the run's
pods, records which node, and reports `spares_ready` down by one. Re-tainting
a repaired node is a person's job, or a later rule's.

## 6. Testing without GPUs

Everything is proven on CPU-only k3d, with no GPU and no LLM spend.

| Level          | What                                                                                                                                                                                                                                                                                                                                                                                                                                      | Where                                                                                           |
| -------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------- |
| Planner        | Table tests over (state, findings, policy, budget) → actions: every rule, the invariants, deterministic ids, a node with two runs, a run not selected, a halted budget                                                                                                                                                                                                                                                                    | forge `pkg/mlremediate`, `-short`                                                               |
| KCL            | Schema checks (an unknown `on` or `do`, `act` without rules, an action before its slice, `replace` with no spares and no `full_restart`), render goldens with and without the block (byte-identical when absent)                                                                                                                                                                                                                          | forge `kcl/tests`, render goldens                                                               |
| Reconcilers    | envtest (`pkg/controller/controllertest`) with the JobSet, TrainJob and Kueue CRDs: a node condition → cordon → pods deleted; a restart mid-action does not act twice; the admission policy refuses a node label change                                                                                                                                                                                                                   | forge, `testkit.Slow`                                                                           |
| Cluster, forge | k3d + fake-gpu-operator 0.2.1 + Kueue 0.21.0 + JobSet 0.13.0 and a CPU PyTorch gloo JobSet. Triggers: a patched node condition (`kubectl patch node --subresource=status`), a fake device marked unhealthy (allocatable drops), a planted `NVRM: Xid 79` kernel line (`internal/k3dkmsg`) read by NPD. Asserts: cordon, the replacement pod on the spare node, the restart-attempt label moved, the reports a stub control plane received | forge `TestE2EMLRemediation*` (tag e2e), beside `internal/cli/ml_discover_k3d_e2e_test.go`      |
| Scale          | **KWOK** (new to the repo): 500 fake GPU nodes, spare admission and preemption under Kueue, the `max_cordoned` invariant when 100 nodes go bad at once                                                                                                                                                                                                                                                                                    | forge e2e, nightly                                                                              |
| End to end     | The real control plane: a finding → a proposal in the Inbox → approval → the executor pulls and acts → `ml.remediation.applied` and `MlRecovery.automatic = true` on the attempt                                                                                                                                                                                                                                                          | control-plane `e2e/ml_remediation`, registered in `scripts/e2e-nightly.sh` beside `ml_training` |

**The scale lane as built.** `TestE2ENightlyMLRemediationKWOKScale` (forge
`internal/cli`, nightly only) runs the executor's image in `act` on k3d with
500 KWOK GPU nodes in one pool and a one-pod JobSet on 200 of them. 100 of
those nodes go bad at once (an `xid-drain-node` signal each). The executor
cordons exactly `max_cordoned` (50), never more, and suppresses the other 50.
It replaces and resumes the 50 runs on healthy nodes (about 25 s each on the
machine that proved it), and it does not halt. KWOK's stock `pod-delete` stage
skips the kubelet's `Failed` phase, so the lane replaces it with stages that
fail a deleted pod first, which is what makes JobSet restart the gang. The
planner's share is `pkg/mlremediate/scale_test.go` (`-short`, milliseconds).
Spare admission and preemption under Kueue at this scale wait for the executor
and `forge.Spares` (#3498) to share a base.

Required cases within those levels:

- Activity/report tests record proposed → approved → applied for one action
  and assert three distinct UUID event ids with the same action target. A
  failed transition is also retained, retries of each transition occurrence
  add no event, and two failed occurrences produce two events. Replay after
  restart reuses the original occurrence ids and adds no duplicates.
- RBAC/render and admission tests prove that only `act` grants JobSet patch
  in the declared training namespaces. With the executor identity, a patch
  of only `forge.dev/remediation` succeeds; changing the spec, status, labels,
  owner references or any unrelated annotation is denied, as is a write
  outside those namespaces. A reconciler restart after marking completion
  reads that annotation and does not repeat the run action.

Real detection latency, NVSentinel's interplay and spares at scale are proven
only on hardware, at the first design partner.

## 7. Public surfaces

All additive under semver major 1: new schemas, fields, RPCs, events, enum
values and a scope. Nothing existing changes shape.

### 7.1 KCL (forge)

```python
import forge

ml_stacks = [forge.MLStack {
    cluster = forge.ClusterTarget {cluster = "gke_acme_h100"}
    queue = forge.Adopt {kind = "kueue", namespace = "kueue-system"}
    node_health = forge.Adopt {kind = "nvsentinel", namespace = "nvsentinel"}
    spares = [forge.Spares {queue = "h100-research", nodes = 2, prepull = True}]
    remediation = forge.Remediation {
        mode = "act"                          # off | recommend | act; default recommend
        namespaces = ["research"]             # the runs it may act on
        rules = [
            forge.RemediationRule {on = "gpu_error", do = ["cordon_node", "replace", "resume"]}
            forge.RemediationRule {on = "node_lost", do = ["replace", "resume"], approve = True}
        ]
        max_actions_per_hour = 6
        max_cordoned = "10%"
        notify = ["reliant-inapp", "training-oncall"]   # receiver names (Observability.alerts)
    }
}]
```

- **`forge.Remediation`**: `mode`, `namespaces`, `queues` (optional; narrows
  by `kueue.x-k8s.io/queue-name`), `rules`, `max_actions_per_hour`,
  `max_cordoned`, `notify`, `executor` (a `forge.RemediationExecutor`, or
  `False` for none in `recommend`), `signal_max_age` (how old a control-plane
  signal may be to drive `act`, default `"10m"`).
- **`forge.RemediationRule`**: `on` (closed set: `gpu_error`, `node_lost`,
  then `hang`, `straggler`, `loss_spike` as their slices land), `do` (closed
  set, [section 2.5](#25-the-actions)), `after` (a duration the trigger must
  hold), `approve` (default `False`), `skip_data` (rewind only).
- **`forge.RemediationExecutor`**: `image` (required for an executor to run;
  `forge.ML_REMEDIATOR_IMAGE` is the release's), `namespace` (default `forge-ml-remediation`), `replicas` (default 2),
  `resources`.
- **`forge.Spares`**: `queue` or `standby_selector`, `nodes`, `prepull`.
- **Where the block attaches** is [decision R1](#10-owner-decisions-decided-2026-12-09):
  recommended on `forge.MLStack` (cluster scope, selecting runs by namespace
  and queue, so it works for observed runs today) and later also on
  `forge.Resilience` inside `forge.Training` (§4.8), the same type, where a
  template's block overrides its cluster's for that template's runs.
- **`notify`** names receivers, as `AlertRoute.receiver` does
  (`kcl/schema.k:8891-8898`), never a channel or a URL. §4.8's sketch wrote
  `"slack:#training-oncall"`; under this design that is a declared
  `forge.AlertReceiver` named `training-oncall` whose channel is entered in
  the console ([decision R8](#10-owner-decisions-decided-2026-12-09)).
- **Render output**: `output.ml_remediation`, one entry per block, the
  `forge.dev/ml-remediation/v1` document the executor and the control plane
  read (cluster, mode, rules, budgets, notify, executor image, `rbac`, policy
  digest). Every key always present and keys only added, as for
  `output.ml_stacks`. The same document is rendered into the bundle as a
  ConfigMap labelled `forge.dev/component: ml-remediation` on the stack's
  cluster, in every mode but `off`: the copy the control plane reads from the
  recorded bundle (R9) and, from slice 3, the executor's own configuration.

### 7.2 CLI (forge)

- `forge ml remediation plan <env> [--context <ctx>] [--json]`: the dry run
  ([section 4.2](#42-the-dry-run)), exit codes 0, 1 and 2.
- `forge ml remediations [--cluster] [--state] [--json]`: reads the control
  plane's proposals and actions, beside the `forge ml` read verbs of §5.2.
- `forge cluster connect --dry-run` additionally prints the rules of every
  Role and ClusterRole the render declares (output added, flags unchanged).

### 7.3 RPCs (control-plane)

A new `MlRemediationService`, separate from `MlEarlyAccessService` because the
executor's credential must reach only its own two RPCs:

| RPC                     | Caller        | Auth                                                                                                |
| ----------------------- | ------------- | --------------------------------------------------------------------------------------------------- |
| `ListMlRemediations`    | person, agent | ML entitlement, org member                                                                          |
| `GetMlRemediation`      | person, agent | as above                                                                                            |
| `ApproveMlRemediation`  | person        | an org role that may remediate; a token needs `approvals:decide`                                    |
| `DeclineMlRemediation`  | person        | as above                                                                                            |
| `ResumeMlRemediation`   | person        | as above (lifts a budget halt)                                                                      |
| `PullMlRemediationWork` | executor      | new scope `ml:remediate`, bound to one (org, cluster)                                               |
| `ReportMlRemediation`   | executor      | `ml:remediate`; action row keyed by action id, events deduplicated per transition occurrence (§4.3) |

`PullMlRemediationWork` is a long poll (up to 25 s) with a cursor. The request
carries the executor's version, policy digest, mode, leader identity and an
RBAC self-check (a `SelfSubjectRulesReview` of what it actually holds); the
response carries approved actions, control-plane signals for the cluster, and
whether it is halted. The control-plane planner's proposals and the
executor's reports land in one table, `controlplane.ml_remediations` (org,
action id, cluster, rule, action, subject, run, attempt, state, mode, policy
digest, evidence, approver, expiry, outcome), plus
`controlplane.ml_remediation_executors` (one row per org and cluster: version,
digest, mode, last pull). A proposal moves its finding to `fix_proposed` (the
unused state, control-plane `internal/mlfindingstore/service.go:62`).
Additive proto fields: `MlFinding.remediation_id`,
`MlFixKind.ML_FIX_KIND_REMEDIATION`, `MlRecovery.remediation_id`
(`MlRecovery.alert_id`, the demo's "alert rule whose action ran", stays as
is).

**The executor's credential** is [decision R3](#10-owner-decisions-decided-2026-12-09).
Recommended: the executor exchanges its own projected ServiceAccount token
(audience: the control plane) for a short-lived `ml:remediate` token, verified
against the cluster issuer `forge cluster connect` already registers, through
`ExchangeFederatedToken` (control-plane
`proto/services/access_token/v1/access_token.proto:182-205`) with a new
federation class for cluster identities beside the CI one
(`pkg/accesstoken/federation.go`). No secret is stored in the cluster and the
control plane never writes to it. The fallback, a service-account key the
control plane delivers as a declared Secret through the existing delivery
grant (as the telemetry token is, `EnsureExternal`, control-plane
`internal/telemetrytoken/contract.go:463`), works today but stores a
credential in the cluster and depends on the hub reaching it to renew.

**The fallback as built.** `forge.RemediationExecutor {credential = "key"}`
(default `"federated"`) makes forge list the Secret
`forge-ml-remediator-key` in the executor's namespace as a derived
`forge.ControlPlaneSecret` of kind `ml_remediate_key` (key `token`; never
declared by hand). So the env shape tells the control plane what to deliver,
and connect's delivery grant names it. The Deployment mounts it as an optional
Secret and sets `FORGE_ML_REMEDIATOR_CREDENTIAL=key`. The executor then
authenticates with the key alone, re-reading it on every call, and never
exchanges its ServiceAccount token. The control plane delivers and renews an
`ml:remediate` key bound to the connected cluster through the same reconciler
that delivers the telemetry token.

### 7.4 Events, alerts and the Inbox

- The six `ml.remediation.*` activity events of
  [section 4.5](#45-every-action-an-activity-event-with-evidence).
- Built-in alert rules over the event log records, routed by `notify`:
  `MlRemediationProposed` (info), `MlRemediationFailed` (warning),
  `MlRemediationStorm` (critical: the budget halted the executor), and the
  findings `ml-remediation-executor-missing`, `ml-remediation-config-skew`,
  `ml-remediation-unverified`, `ml-remediation-duplicate-executor` and
  `spares-depleted`. This is how settled item 5 already notifies access
  requests: through alerting, not a bespoke Slack path.
- reliant: `INBOX_ITEM_KIND_ML_REMEDIATION = 18` for a pending proposal, with
  Approve and Decline calling the control plane. Whether reliant's
  `ListInbox` fetches it from the control plane or the web Inbox merges a
  control-plane list (as it reads alert notifications today) is settled in
  slice 2's reliant PR.
- Workflow triggers (decision 27's `forge` manifest): `ml.remediation.proposed`
  and `ml.remediation.failed`, with payload schemas.

## 8. Security

- The executor holds no credential to the control plane but a short-lived,
  single-cluster `ml:remediate` token, which can pull work and report and
  nothing else: not read telemetry, not approve, not launch.
- A compromised control plane cannot act on a cluster in `recommend` (the
  executor holds no write RBAC), and in `act` can only feed signals and
  approvals into a policy the cluster's own declaration bounds: the declared
  namespaces, rules and budget, the invariants, and the admission policy.
- A compromised executor can cordon nodes, delete training pods and patch
  JobSet completion annotations in the declared namespaces, within the
  admission policy, and nothing else. The budget halts a loop; `max_cordoned`
  caps the blast radius.
- Approvals are a person's (`approvals:decide` for a token), recorded with
  who and when, and they expire.

## 9. Rollout slices

Recommend-only first. Each slice ships alone and is useful alone.

| Slice | Repo                   | What lands                                                                                                                                                                                                                                         | Proven by                                                                                          |
| ----- | ---------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------- |
| 1     | forge                  | `pkg/mlremediate` (the planner); `forge.Remediation` and `RemediationRule` on `MLStack` with `mode` `off` or `recommend` only (`act` refused at render, naming slice 4); `output.ml_remediation`; `forge ml remediation plan`                      | Planner table tests; render goldens; `plan` against k3d with fake GPUs                             |
| 2     | control-plane, reliant | Proposals from the control-plane planner (needs slice 1 through the pin train): `MlRemediationService` read and decide RPCs, `ml_remediations`, `fix_proposed`, the activity events, the alert rules, the Inbox item; approval hands over commands | control-plane integration tests; `e2e/ml_remediation`, recommend half                              |
| 3     | forge, control-plane   | The executor in `recommend`: the image and its release, the Deployment, the observe role, the credential exchange (R3), `PullMlRemediationWork` and `ReportMlRemediation`; `connect --dry-run` prints rendered role rules                          | envtest; forge k3d e2e with a stub control plane; control-plane e2e with the executor proposing    |
| 4     | forge, control-plane   | `act` for `gpu_error` and `node_lost` with `cordon_node`, `replace` (by pod deletion onto existing capacity), `resume` (verify only); the act role and admission policy; the budget and halt; `approve = True` executed by pull                    | k3d chaos e2e: a planted Xid → cordon → restart → recorded; the storm halt; an approval round trip |
| 5     | forge                  | `forge.Spares`: Kueue placeholders with priority classes and pre-pull; tainted standby; `spares-depleted`; `accel-idle` skips spares                                                                                                               | k3d: the restarted pod lands on the spare in seconds; KWOK at 500 nodes                            |
| 6     | forge, control-plane   | `hang` and `straggler` (control-plane signals from the SDK series), `restart_workers`, `dump` once its mechanism is verified                                                                                                                       | SIGSTOP on one rank; a sleep in one rank's step                                                    |
| 7     | forge, control-plane   | `loss_spike` and `rewind`, on the ledger table and fencing (decision 25, ml-mvp §3.3); `forge.Resilience.remediation` on `forge.Training` (E4)                                                                                                     | Rewind on CPU with a skipped data range; lineage exact                                             |

Slices 1 and 5 do not depend on each other and can run in parallel; slice 2
needs slice 1's planner in control-plane's forge pin; slice 3 needs slice 2's
RPCs; slice 4 needs slice 3.

## 10. Owner decisions (decided 2026-12-09)

Numbered R1 to R9 so they do not collide with the ML proposals' decisions 1
to 57. The owner accepted every recommendation of R1 to R8 ("I accept all 8",
2026-12-09 19:53Z) and chose (a) for R9 (21:16Z), raised while building slice
2; they are recorded in [Settled](#settled-owner-2026-12-09). The options that
were weighed, for the record:

| #   | Decision                                                         | Options                                                                                                                                                                                                                                                                                                                                                                                                           | Recommendation                                                                                                                                                                                                                                                                                                          |
| --- | ---------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| R1  | Where `forge.Remediation` attaches                               | (a) On `forge.MLStack` (cluster scope, runs selected by namespace and queue), and later also on `forge.Resilience` in `forge.Training`, the same type, the template's block overriding. (b) Only on `forge.Training`, as §4.8 sketches. (c) A top-level Bundle field with selectors                                                                                                                               | (a). `forge.Training` lands in E4, and node remediation is about the cluster's nodes, not one template; (a) works for observed runs now and keeps §4.8's placement for template-specific rules                                                                                                                          |
| R2  | Where the executor's image comes from                            | (a) A forge-published image, built and signed by forge's release, digest-pinned in `kcl/base.k`, overridable per block. (b) Scaffolded into the team's project (`forge scaffold operator`) and built by their pipeline                                                                                                                                                                                            | (a). One tested binary per forge version, upgraded with forge; making every team maintain the 3 a.m. component, with every fix a codemod, is the wrong trade. It is forge's first runtime image in customer clusters, a new release artifact                                                                            |
| R3  | The executor's credential to the control plane                   | (a) Federated: its projected ServiceAccount token, verified against the issuer connect registers, exchanged for a short-lived `ml:remediate` token (a new federation class). (b) A service-account key delivered as a Secret by the delivery grant                                                                                                                                                                | (a). No stored secret and no control-plane write into the cluster, which keeps decision 24's "works when the hub cannot reach the cluster". (b) as the fallback for a cluster whose issuer cannot be registered                                                                                                         |
| R4  | What approving a proposal does                                   | (a) In `recommend`, it records the decision and hands over commands; execution on approval is an `act` feature per rule (`approve = True`, pulled by the executor). (b) Approval executes through the executor in `recommend` too                                                                                                                                                                                 | (a). An executor that can execute on approval holds the write grant, which §8 reserves for `act`; (b) would make `recommend` hold `act`'s RBAC under another name                                                                                                                                                       |
| R5  | May a control-plane signal (a finding) trigger `act`             | (a) Yes, as evidence the executor's own policy and budget judge, when fresher than `signal_max_age` and the subject is unchanged. (b) No: control-plane signals only ever propose; `act` triggers only on in-cluster signals                                                                                                                                                                                      | (a). Xid classes from DCGM and the kernel log, and later stalls and stragglers, are visible only in telemetry; (b) would leave `act` blind to most GPU faults. The control plane still never executes                                                                                                                   |
| R6  | The executor's local record                                      | (a) Annotations on the subject plus Kubernetes Events; no CRD. (b) A `RemediationAction` CRD with status                                                                                                                                                                                                                                                                                                          | (a). The cluster already holds this state; a CRD is a schema to carry for all of major 1. Revisit if a design partner needs `kubectl get remediations`                                                                                                                                                                  |
| R7  | What happens at `max_actions_per_hour`                           | (a) Halt until a person resumes it (an RPC, or an annotation when the control plane is unreachable); triggers become proposals and `MlRemediationStorm` pages. (b) Stop for the rest of the rolling hour, then act again                                                                                                                                                                                          | (a). Hitting the cap means something systemic (a driver rollout, a fabric fault); acting again on its own an hour later repeats the storm                                                                                                                                                                               |
| R8  | `notify` syntax                                                  | (a) Receiver names, as `AlertRoute.receiver`, routed through alerting. (b) §4.8's `"inbox"` and `"slack:#channel"` strings                                                                                                                                                                                                                                                                                        | (a). KCL refuses channels and URLs in routes today (`kcl/schema.k:8895-8898`), and settled item 5 already notifies through alerting; (b) would be a second notification path                                                                                                                                            |
| R9  | How the control-plane planner learns a cluster's declared policy | (a) forge renders the policy as a labelled ConfigMap (`forge.dev/component: ml-remediation`), in `recommend` too, and the control plane reads it from the bundle `DeployService.RecordBundle` records. (b) Widen the cluster inventory to ship that ConfigMap's `data`. (c) No control-plane proposals until the executor reports its policy (slice 3). (d) Ignore the declaration and propose with default rules | (a). No new RPC, no hole in the inventory's never-`data` guard (`pkg/deploy/observability_kubernetes.go:172`), and the document is verified; skew with the live cluster is caught once the executor reports its digest. (c) breaks "recommend works without an executor"; (d) ignores the declared namespaces and rules |
