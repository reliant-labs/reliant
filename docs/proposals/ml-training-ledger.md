# The training-run ledger: durable runs, attempts and checkpoint fencing

**Status:** accepted. The direction was already settled: reliant-for-ml
decision 25 puts the training-run ledger in control-plane Postgres, per org, and
defers the table until "attempts and fencing need durable state: checkpoint
publish and fencing, SDK-written data, launches". This document is the design
for that deferred piece. The owner accepted the recommendation of each of
decisions 1–7 on 2026-12-09 ("I accept all 7", 19:53Z), including the narrow
amendment to reliant-for-ml decision 26
([Settled](#settled-owner-2026-12-09)). Decision 8 (checkpoint provenance),
added in review after that list, was decided the same day (21:17Z) on option
(c): resume is bound to the run's own storage
([section 9](#9-owner-decisions)).
**Date:** 2026-12-09
**Related:** [reliant-for-ml.md](reliant-for-ml.md) (§2 item 1, §4.3, §4.5,
decisions 23–32), [ml-mvp.md](ml-mvp.md) (§3.1 what a run records, §3.3
checkpoints, fencing and resume, slice S6, golden-path step 4),
[ml-spec/00-object-model.md](ml-spec/00-object-model.md) (§2.3 checkpoints and
lineage, §2.4 the closed set of attempt end reasons, §11 storage shape),
[ml-spec/parts/01c-training-traces-profiling.md](ml-spec/parts/01c-training-traces-profiling.md)
(§1.7, §1.8 and §2: checkpoint and attempt semantics),
[start-anywhere.md](start-anywhere.md) (every piece works alone).

## Summary

A training run today is fenced by a file. `reliant_forge.train` raises an
`EPOCH` file to its attempt number under a file lock and publishes a checkpoint
with an exclusive create, but the check and the create are two operations, so
two attempts on two hosts can both pass the check. The SDK says so itself:
"the fence is best-effort across hosts; the durable fence is the control-plane
ledger, which arrives with its table". Runs and attempts are also derived only
from cluster inventory and telemetry in ClickHouse. Nothing durable records
them, so an attempt's end reason disappears when the telemetry expires.

This proposal adds that table and the protocol that uses it:

1. **Five tables in control-plane Postgres, per org:** runs, phases, attempts,
   an epoch log, and checkpoints, plus typed lineage edges. Every row carries
   `org_id`.
2. **A fencing protocol.** Each process-group incarnation of an attempt is given
   a strictly increasing **epoch** by the ledger when it begins. A publish
   presents its epoch and incarnation. One Postgres transaction, holding the
   phase's row lock, accepts the publish only while that epoch is current, so a
   stale attempt's publish is refused atomically.
3. **Graceful degradation.** When the control plane is unreachable, the SDK
   falls back to today's file fence after a bounded retry and records the
   checkpoint as **unfenced**. It reconciles with the ledger when it can reach
   it again. Training never blocks waiting on the control plane.
4. **One narrow credential for training pods.** A new access-token scope,
   `ml:ledger`, is delivered as a new `forge.ControlPlaneSecret` kind,
   `ml_ledger_token`, bound to one environment and mounted only into workloads
   that declare it.
5. **One source of truth per field.** Live state stays derived from inventory
   as it is today. The ledger owns identity, epochs, publishes and lineage, and
   it records an attempt's end reason once that attempt is final. `ListMlRuns`
   and `GetMlRun` keep their shape and their run ids.

Everything is additive under semver major 1: a new service, new tables, a new
scope, a new secret kind, new optional SDK settings. An SDK with no ledger
configured behaves exactly as it does today.

## Settled (owner, 2026-12-09)

The owner accepted the recommendation of each decision in
[section 9](#9-owner-decisions) ("I accept all 7", 2026-12-09 19:53Z). Item N
is decision N, and the sections that raised each one describe the chosen
option.

1. **The training pod's credential is a new `ml:ledger` scope** on an access
   token bound to one environment, delivered as a new `forge.ControlPlaneSecret`
   kind, `ml_ledger_token`, and mounted only into workloads that declare it
   (§5.2). The projected ServiceAccount token exchange (option c) is the
   hardening step after it. The telemetry JWT is not accepted on the ledger.
2. **The SDK calls the ledger with a minimal Connect-JSON client** on the
   Python standard library (`urllib`), for the three ledger RPCs only, active
   only when a ledger is configured. This amends reliant-for-ml decision 26
   ("no transport or client of its own") narrowly; reliant-for-ml records the
   amendment.
3. **An unreachable control plane never blocks training.** The SDK retries
   within a bound (30s by default), then falls back to the file fence, records
   the checkpoint as unfenced and reconciles later; `FORGE_ML_LEDGER=required`
   opts into strict (§4.3).
4. **The write RPCs live in a new `MlTrainingLedgerService`** at version
   1.0.0, machine-callable, not on `MlEarlyAccessService` (§6).
5. **Derived while live, recorded when final.** The ledger owns identity,
   epochs, publishes and lineage; inventory owns live state; the reconciler
   writes each attempt's end reason once, when it is final; only SDK- or
   launch-registered runs get rows (§3.2).
6. **The reconciler supersedes stale attempts from inventory**, in its own
   slice after the core (§4.4).
7. **The newest published checkpoint wins whether the ledger or the file
   fenced it**, and a file-fenced claim from an already-superseded attempt is
   recorded as orphaned and never resumable (§4.3).

8. **Resume is bound to the run's own storage** (owner, 2026-12-09 21:17Z,
   option c of decision 8). The SDK resumes from a ledger-published checkpoint
   only when its URI lies inside the run's own `FORGE_CHECKPOINT_ROOT` and the
   manifest digest and every shard's sha256 match. Otherwise it refuses that
   checkpoint, logs it, and falls back to the newest checkpoint that passes. The
   ledger records the checkpoint root each attempt declares at Begin and rejects
   a publish whose URI lies outside it. A stolen `ml:ledger` token alone then
   cannot make training load bytes the training workload did not write; that
   needs write access to the run's storage. What it can still do is deny
   availability (a stolen fence) or point resume at genuine but stale state
   (§8).

## 1. Current state

### 1.1 The SDK's file fence

`sdk/python/src/reliant_forge/train/_checkpoint.py`:

- **Layout:** the module docstring (lines 1–21) sets out the layout under
  `FORGE_CHECKPOINT_ROOT`: `EPOCH`, `EPOCH.lock`,
  `attempt-<n>/step-<k>/shard-<rank>.{reserved,pt,done}`, a `manifest.json`
  written last, and `published/step-<k>.json`.
- **`raise_epoch`** (`:222-238`) takes an `fcntl.flock` on `EPOCH.lock` and
  raises `EPOCH` to the attempt, never lowering it. It runs when the store is
  constructed (`:207`), which `Run.__init__` does before the first step
  (`_run.py:63-66`).
- **`save`** (`:245-349`) reserves `shard-<rank>.reserved` with `O_EXCL`
  before writing a shard (`:264-300`). Rank 0 waits for every `.done`, then
  writes the manifest (`_finalize`, `:351-380`).
- **`_publish`** (`:397-423`) reads `EPOCH` and compares it with the attempt
  (`:399-404`), then creates `published/step-<k>.json` with `O_EXCL`
  (`:412-415`). These are the two operations the docstring warns about. Between
  them, attempt 2 can raise `EPOCH` while attempt 1, which has already passed
  the check, creates the record. The lock is not held across them.
- **Advisory locks on shared filesystems** depend on the filesystem: NFS lock
  managers vary, and an object store has none. The training skill already
  requires "POSIX advisory locks, exclusive creates, rename and fsync across
  nodes" (`internal/templates/project/skills/forge/deploy/training/SKILL.md:125-128`).
- **Resume** reads only `published/` (`latest_published`, `:437-444`), or the
  record `FORGE_RESUME_FROM` names.
- **Outcome of every save** is on its span: `ml.checkpoint.published`,
  `ml.checkpoint.fenced`, `ml.checkpoint.manifest_digest`
  (`_attrs.py:17-23`).

### 1.2 Run identity

- **`_identity.resolve`** (`_identity.py:52-103`) works out the run id and the
  attempt:
  - The run id is `FORGE_RUN`, which a training template renders as the JobSet
    UID (`SKILL.md:110`, `kcl/tests/positive_ml_training_template.k:137`).
  - The attempt is `FORGE_ATTEMPT`, else `FORGE_RESTART_ATTEMPT + 1`, where
    `FORGE_RESTART_ATTEMPT` is JobSet's `restart-attempt` label (`:111`).
  - Rank and world size come from torch.distributed or the environment.
- **Checkpoint root:** `FORGE_CHECKPOINT_ROOT` is `/ckpt/$(FORGE_RUN)`, so one
  directory is kept across attempts (`SKILL.md:112`).
- **The attempt number is not a fencing token.** Within one JobSet restart
  attempt, a Job can replace a failed pod (`backoffLimit`), and TorchElastic
  can re-form the process group. Both incarnations carry the same number. An
  old incarnation on a partitioned node that the kubelet has not killed is
  exactly the stale writer that ml-mvp §3.3 describes.

### 1.3 The derived runs (phase 1, no table)

control-plane `internal/mltraining` derives runs at read time.

- **Inputs and service:** it reads the org's tenant ClickHouse through the
  observability read gate (`service.go:1-18`, `Training` at `:86-100`). The
  rows are the Kubernetes inventory of Kueue Workloads, JobSets, TrainJobs,
  Jobs, Pods and Events, plus the SDK's spans and logs.
- **Assembly rules:**
  - **One run per JobSet.** The run id is the JobSet UID, the run's project is
    its namespace, and `launched_via` is `"observed"` (`assemble.go:228-235`).
  - **One attempt per JobSet restart**, numbered from the `restart-attempt`
    label.
  - **End reasons are classified** from Kueue and pod evidence into the closed
    set (`endReason`, `:965-990`; `faultReason`, `:1003-1016`).
- **Checkpoints** are the SDK's save spans. A save is DURABLE when it was
  published and not fenced (`checkpoints`, `:1407-1433`). `lastDurable`
  (`:1302-1310`) feeds `steps_lost`.
- **Ids:** a checkpoint's id is `<run_id>/<phase_key>/<step>` (`:1296-1298`),
  so a fenced save and a published save of the same step share an id today.
- **Lookup:** `Training.Find` (`:69-93`) resolves a run by id, by name, or by
  `namespace/name`.
- **The RPCs** are `MlEarlyAccessService.ListMlRuns` and `GetMlRun`
  (`proto/services/ml_early_access/v1/ml_early_access.proto:299`, `:312`).
  - **Messages:** `MlRun` `:1631`, `MlAttemptEndReason` `:1752` (17 values,
    matching spec 00 §2.4), `MlAttempt` `:1772`, `MlCheckpointStatus` `:1893`,
    `MlCheckpoint` `:1901`, `MlLineageEdgeKind` `:2124`.
  - **Callers:** every rpc of the service is human-only. A machine caller gets
    `PermissionDenied` with reason `human_only`
    (`internal/handlers/ml_early_access/gate.go:21-30`).
  - **Its status:** the service is unreleased, and its comment says it is
    "deliberately NOT the proposal's MlService" (`:40-45`).

### 1.4 How a pod could reach the control plane today

It cannot call an RPC.

- **The telemetry JWT.** The only control-plane credential in a customer pod is
  the per-environment telemetry JWT.
  - **What it is:** an ES256 JWT with `aud=otlp` and the claims `org_id`,
    `env_id`, `source` and `jti`, with no scopes
    (control-plane `internal/telemetrytoken/contract.go:6-17`, `:109`).
  - **How it arrives:** it is written to the Secret `reliant-otel-auth`
    (`:114`).
  - **Which pods get it:** it is mounted into **every** cluster workload in the
    Secret's namespace (forge `kcl/render.k:1070-1081`, `:1222`).
  - **Who accepts it:** only the OTel gateway's `otlp/env` receiver
    (control-plane `deploy/kcl/lib/observability/gateway.k`). The public edge
    `otlp.reliantapi.com` routes only the OTLP signal paths and answers 404 to
    anything else (`deploy/kcl/lib/otlp_public.k:30-37`, `:110`).
- **Connected clusters work the other way round.** The control plane holds a
  least-privilege ServiceAccount token and calls _into_ the cluster
  (`internal/clusterregistry/connect.go:21-26`).
- **Machine RPC callers use `rlat_` access tokens.** Scopes come from forge's
  closed set (`pkg/accesstoken`). It is aliased in control-plane
  `internal/accesstoken/scope.go:1-80`, which holds the database CHECK
  `ck_cp_access_tokens_scopes`, last widened by
  `db/migrations/20261209123054_access_tokens_runbooks_scopes.up.sql`. A token
  can be bound to one environment.
  - **How a token's org is decided:** it comes from the token row, never from
    the request. `RecordMlEvalRun` is the ML precedent: a machine credential
    records only into its own org, needs a scope, and needs the `ml`
    entitlement (`internal/handlers/ml_early_access/evals.go:132-155`).
  - **Narrow upload scopes already exist**, such as `tests:write` and
    `sbom:write` (forge `pkg/accesstoken/scope.go:346-392`,
    `catalog.go:207,217`).
- **An app off Reliant Cloud already reads from the control plane with a
  narrow, env-bound token.** Its three variables are the precedent for this
  proposal's environment (`FORGE_CHANGES_URL`, `FORGE_CHANGES_ENVIRONMENT_ID`,
  `FORGE_CHANGES_TOKEN`, forge `pkg/changes/controlplane.go:21-35`,
  `docs/changes.md`). That token carries `changes:read`.
- **A per-principal rate limiter exists:** an in-memory token bucket per
  replica (`internal/obsratelimit/obsratelimit.go:1-15`).
- **Table conventions:** an ML table is `controlplane.ml_*` with
  `org_id … REFERENCES controlplane.organizations(id) ON DELETE CASCADE`. It
  has an `(org_id, …)` index, `forge:owner` on `org_id`, no row-level
  security, and org scoping done in the handler
  (`db/migrations/20261202040604_ml_eval_runs.up.sql`).

## 2. Design overview

```
training pod (rank 0)                  control plane                        Postgres (per org rows)
─────────────────────                  ─────────────                        ───────────────────────
init()  ── BeginMlAttempt ───────────▶ MlTrainingLedgerService  ──tx──▶    ml_runs, ml_run_phases
        ◀── epoch, incarnation,         (token: ml:ledger, env-bound)        ml_run_attempts, ml_run_epochs
            resume checkpoint                                                 ml_lineage_edges (resumed_from)
save(k): shards → .done → manifest
        file EPOCH check (local)
        ── PublishMlCheckpoint ──────▶ SELECT phase FOR UPDATE;             ml_checkpoints
           (epoch, incarnation,         epoch current? → published
            manifest digest)            else → refused (fenced)
        published/step-k.json (O_EXCL)
close() ── EndMlAttempt ────────────▶  exit evidence                        ml_run_attempts.exit_*

                                        ml_ledger_reconciler (worker):
                                        inventory says attempt n+1 exists ─▶ ml_run_phases.superseded_below
                                        attempt n final ─▶ end_reason recorded
```

Two rules shape the design:

- **Isolate storage before fencing the publish.** With a ledger configured
  and not explicitly `off`, each process-group incarnation writes under
  `attempt-<n>/phase-<hex-encoded-phase-key>/incarnation-<random-128-bit-hex>/step-<k>/`.
  This prefix contains all shard reservations, shards, completion markers and
  the manifest. Exclusive creates and write-once final files remain mandatory;
  a replacement group never reuses or cleans up its predecessor's prefix.
  Different incarnations of the same attempt can therefore save the same step
  without colliding with old reservations or consuming old `.done` markers.
  The publish record remains shared: the ledger decides which immutable
  manifest resume may use, and its URI names this exact incarnation's path.
  The same isolation applies during degraded saves, even if Begin has never
  succeeded; it does not depend on receiving an epoch. Without a ledger
  configured, or with `ledger=off`, the existing layout is unchanged.
- **The fence is a token, not a lease.** No decision depends on a wall clock or
  a lease expiry. A stale attempt can wake from `SIGSTOP` hours later, and its
  epoch is still compared at commit time (fencing tokens, as Kleppmann
  describes them).

## 3. Schema

Expand-only migrations, one table per concern. The names follow `ml_eval_runs`.
Constraints are added `NOT VALID` in one migration and validated in the next,
following the repo's validate-migration pattern.

### 3.1 Tables

**`controlplane.ml_runs`: one training run.**

| Column                                   | Type               | Notes                                                                                                                                                                                                          |
| ---------------------------------------- | ------------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `org_id`                                 | TEXT FK, CASCADE   | `forge:owner`. Taken from the credential, never from the request.                                                                                                                                              |
| `id`                                     | TEXT               | The run id the SDK presents: `FORGE_RUN`, the JobSet UID for an observed run, which matches today's derived id. A launch (phase E4) mints it. PK `(org_id, id)`, so one org cannot claim another org's run id. |
| `environment_id`                         | TEXT               | From the token's environment binding.                                                                                                                                                                          |
| `project`                                | TEXT               | The namespace or hosted project the SDK reports. Display only.                                                                                                                                                 |
| `source`                                 | TEXT CHECK         | `sdk` or `launch`.                                                                                                                                                                                             |
| `created_by`                             | TEXT               | `token:<id>` or a user id, as `ml_eval_runs.recorded_by`.                                                                                                                                                      |
| `created_at`                             | TIMESTAMPTZ        | Server time.                                                                                                                                                                                                   |
| `template`, `template_release`, `commit` | TEXT, default `''` | Filled by launches (E4). Empty for SDK-registered runs.                                                                                                                                                        |

**`controlplane.ml_run_phases`: the fence.**

| Column                          | Type   | Notes                                                                                                       |
| ------------------------------- | ------ | ----------------------------------------------------------------------------------------------------------- |
| `org_id`, `run_id`, `phase_key` | PK     | `phase_key` is `train` for the implicit phase (`mltraining.PhaseKey`).                                      |
| `kind`                          | TEXT   | The `MlPhaseKind` value. `''` for the implicit phase.                                                       |
| `current_epoch`                 | BIGINT | The epoch of the incarnation that may publish. Starts at 0, and only ever rises.                            |
| `current_incarnation`           | TEXT   | The holder's incarnation key (§4.1).                                                                        |
| `max_attempt`                   | INT    | The highest attempt number that has begun.                                                                  |
| `superseded_below`              | INT    | An attempt below this number may neither begin nor publish. Raised by the reconciler from inventory (§4.4). |

**`controlplane.ml_run_attempts`: one row per attempt number,** the unit the
console shows.

| Column                                                    | Type             | Notes                                                                                                                                                                                                                                        |
| --------------------------------------------------------- | ---------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `org_id`, `run_id`, `phase_key`, `n`                      | PK               | `n` is the orchestrator's attempt number (1-based).                                                                                                                                                                                          |
| `cluster_id`, `namespace`, `orchestrator_uid`             | TEXT             | From the reconciler (inventory).                                                                                                                                                                                                             |
| `begun_at`                                                | TIMESTAMPTZ      | The first epoch's server time.                                                                                                                                                                                                               |
| `exit_kind`, `exit_detail`                                | TEXT             | The SDK's own evidence: `completed`, `exception` with the exception type, `signal`. Evidence for the classifier, not an end reason.                                                                                                          |
| `end_reason`                                              | TEXT CHECK, NULL | The closed set of spec 00 §2.4, spelled as the `MlAttemptEndReason` suffixes (`completed`, `preempted_by_queue`, … `unknown`), declared `forge:closed-set` against a Go mirror of the enum so lint holds them in step. NULL until finalized. |
| `end_detail`, `ended_at`                                  |                  | Recorded with `end_reason`.                                                                                                                                                                                                                  |
| `start_step`, `end_step`, `steps_lost`, `rewound_to_step` | BIGINT           | Recorded at finalization.                                                                                                                                                                                                                    |
| `resumed_from_step`                                       | BIGINT NULL      | The published checkpoint `BeginMlAttempt` handed out.                                                                                                                                                                                        |
| `finalized_at`                                            | TIMESTAMPTZ NULL | Set once. After that the row is history and is never reclassified.                                                                                                                                                                           |

**`controlplane.ml_run_epochs`: the fencing log,** one row per incarnation.

| Column                                   | Type        | Notes                                                                                                                                                                            |
| ---------------------------------------- | ----------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `org_id`, `run_id`, `phase_key`, `epoch` | PK          |                                                                                                                                                                                  |
| `attempt`                                | INT         | FK to `ml_run_attempts`.                                                                                                                                                         |
| `incarnation`                            | TEXT        | Unique per `(org_id, run_id, phase_key)`. It is the idempotency key of `BeginMlAttempt`.                                                                                         |
| `holder`                                 | TEXT        | Pod name and host as reported. Display only.                                                                                                                                     |
| `world_size`                             | INT         |                                                                                                                                                                                  |
| `begun_at`, `superseded_at`, `ended_at`  | TIMESTAMPTZ | Server time.                                                                                                                                                                     |
| (cap)                                    |             | At most 10,000 per phase. Past that, `BeginMlAttempt` answers `ResourceExhausted` (a restart storm, which the `restart-storm` badge already names), and the SDK degrades (§4.3). |

**`controlplane.ml_checkpoints`: one row per publish decision.**

| Column                                            | Type        | Notes                                                                                                                                                                                   |
| ------------------------------------------------- | ----------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `org_id`, `id`                                    | PK          | `id` is `<run>/<phase>/<step>` for the published row (today's id). A refused or orphaned row adds `@e<epoch>` or `@a<attempt>` (additive).                                              |
| `run_id`, `phase_key`, `step`, `attempt`, `epoch` |             | `epoch` is NULL for a file-fenced claim.                                                                                                                                                |
| `status`                                          | TEXT CHECK  | One of:<br>`published`: resume may use it.<br>`refused`: the fence turned the publish away.<br>`orphaned`: a file-fenced claim from an attempt already superseded when it was reported. |
| `fence`                                           | TEXT CHECK  | `ledger` or `file`. `file` is the degraded path.                                                                                                                                        |
| `reason`                                          | TEXT        | Why a refusal or orphaning happened: `attempt_fenced`, `attempt_superseded`, `checkpoint_step_published`.                                                                               |
| `tier`                                            | TEXT CHECK  | `memory`, `local`, `shared_fs` or `object` (reliant-for-ml §4.5).                                                                                                                       |
| `uri`, `manifest_digest`, `content_digest`        | TEXT        | Each digest is `sha256:<64 hex>`. `content_digest` is the OCI or model digest when known.                                                                                               |
| `bytes`, `world_size`                             |             |                                                                                                                                                                                         |
| `published_at`                                    | TIMESTAMPTZ | Server time.                                                                                                                                                                            |
| unique index                                      |             | Partial unique index on `(org_id, run_id, phase_key, step) WHERE status = 'published'`: the first publish of a step wins, for good.                                                     |
| cap                                               |             | `refused` and `orphaned` rows are capped at 200 per phase, oldest dropped. They are evidence, not state.                                                                                |

**`controlplane.ml_lineage_edges`: typed edges.**

| Column                                     | Notes                                                                                                                                                                                                                                                                         |
| ------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `org_id`                                   |                                                                                                                                                                                                                                                                               |
| `from_kind`, `from_id`, `to_kind`, `to_id` | Subject kinds and ids, in the subject-id grammar of `ml_early_access.proto:28-38`.                                                                                                                                                                                            |
| `kind`                                     | CHECK, mirroring `MlLineageEdgeKind`.                                                                                                                                                                                                                                         |
| `created_at`, `created_by`                 |                                                                                                                                                                                                                                                                               |
| PK                                         | `(org_id, from_id, to_id, kind)`.                                                                                                                                                                                                                                             |
| Who writes which kind                      | This proposal writes `resumed_from` (attempt ← checkpoint). Later phases write:<br>`initialized_from`, from `forge ml fork`, phase E4;<br>`produced` and `promoted_to`, from `forge ml model push --from-checkpoint`, slice S6;<br>`trained_on`, `built_from`, from launches. |

The ledger stores **no step scalars and no params.** Step-keyed scalars belong
to the step-keyed ClickHouse table (decision 25), and params to the
`ml.run.params` log record the SDK already emits (`_run.py:172-188`). The
ledger holds only what must be durable and transactional: identity, the fence,
publishes, final attempt outcomes and lineage.

### 3.2 One source of truth per field

The rule is **derived while live, recorded when final.** While an attempt
runs, its state, timings and evidence change every scrape, and inventory reads
them better than any writer could. Once it has ended, its outcome is history,
and it must outlive ClickHouse retention so that MTBF per pool and goodput
history (reliant-for-ml §4.3, §4.5) can be computed. A run is
**ledger-tracked** when an `ml_runs` row exists. Inventory runs with no ledger
row behave exactly as today.

| Field (proto)                                                              | Source for a ledger-tracked run                                                                                                                                                                                                  | Source otherwise   |
| -------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------ |
| `MlRun.id`                                                                 | Ledger (`ml_runs.id`), equal to the JobSet UID for an observed or SDK run                                                                                                                                                        | JobSet UID (today) |
| `MlRun.name`, `project`, `cluster_ids`, `state`, times, Kueue fields       | Inventory (today's `Assemble`)                                                                                                                                                                                                   | Inventory          |
| `MlRun.launched_via`                                                       | Ledger `source` (`sdk`, `forge ml run`); `observed` when there is no row                                                                                                                                                         | `observed`         |
| `MlAttempt.n`, queued, admitted, running, `spans`, `pod_start`, `recovery` | Inventory                                                                                                                                                                                                                        | Inventory          |
| `MlAttempt.end_reason`, `end_detail`, `steps_lost`                         | **Live:** the classifier (`endReason`), with the ledger's `exit_kind`/`exit_detail` as one more input.<br>**Final:** `ml_run_attempts.end_reason`, written once by the reconciler from the same classifier and never recomputed. | Classifier (today) |
| `MlAttempt.resumed_from_checkpoint_id`                                     | Ledger (`resumed_from_step`, the `resumed_from` edge)                                                                                                                                                                            | Spans (today)      |
| `MlAttempt.epoch` (new)                                                    | Ledger                                                                                                                                                                                                                           | Unset              |
| `MlCheckpoint` existence and `status`, `fence` (new)                       | **Ledger only.** The span attributes `ml.checkpoint.published` and `fenced` are ignored for status.                                                                                                                              | Spans (today)      |
| `MlCheckpoint.save_seconds`, `blocking_seconds`, `size_bytes`              | Spans, joined by `(run, step, attempt)`                                                                                                                                                                                          | Spans              |
| Lineage edges                                                              | Ledger                                                                                                                                                                                                                           | None               |

`mltraining` gains one pure step, `Overlay(runs []*Run, ledger LedgerView)`,
after `Assemble` and before the handlers. It reads the org's ledger rows for
the run ids in the snapshot (one indexed query per request), and also reads
ledger-only runs whose JobSet has aged out of the ClickHouse window. Those
ledger-only runs are rendered from their final attempt rows and checkpoints,
with `state` taken from the last attempt's `end_reason`. `ListMlRuns` and
`GetMlRun` keep their request and response shapes, and their ids. Pure
`Assemble` stays testable from a snapshot, and so does `Overlay` from fixture
rows.

## 4. The fencing protocol

### 4.1 Begin

`BeginMlAttempt` is called by rank 0 when `CheckpointStore` is constructed,
before the first step (where `raise_epoch` is called today).

- **Request:**
  - `run_id` (`FORGE_RUN`), `phase_key`, and `attempt` (the resolved `n`).
  - `incarnation`: a random 128-bit value rank 0 draws once per process-group
    incarnation, plus `HOSTNAME`. Retries reuse it; every replacement or
    re-rendezvous draws a new value even if rank 0's process survives.
  - `world_size`, `holder`, and `project`, which is optional.
  - `resume_from_step`, which is optional and is set only when
    `FORGE_RESUME_FROM` names a checkpoint.
- **Transaction:** one `RunTx(orm.Serializable)`. It upserts the run and the
  phase, then locks the phase row with `SELECT … FOR UPDATE`, and checks the
  following in order:
  1. **The same incarnation was seen before:** return its epoch. This makes
     the call idempotent; a retried Begin is not a new incarnation.
  2. **`attempt < superseded_below` or `attempt < max_attempt`:** refuse with
     `FailedPrecondition`, reason `attempt_superseded`. A newer attempt has
     begun, so this one is stale before it publishes anything.
  3. **Otherwise:** `epoch = current_epoch + 1`. Set `current_epoch`,
     `current_incarnation` and `max_attempt`, stamp the previous epoch's
     `superseded_at`, and insert the epoch row, plus the attempt row when `n`
     is new.
- **Response:** `epoch`, the current published checkpoint to resume from
  (newest `published` step), and the `resumed_from` edge recorded against it.
  A resume names exactly what the ledger handed out, so `steps_lost` is exact
  (reliant-for-ml §4.5).
- **Rank 0 broadcasts** `(epoch, incarnation, resume step)` to the group with
  the existing `_broadcast_json` (`_checkpoint.py:161`), so every rank
  agrees. In degraded mode the epoch can be absent, but the incarnation is
  still broadcast before any rank reserves a shard. Every rank derives the
  same storage prefix (§2); a later successful Begin reuses this incarnation
  and does not move previously written files.
- **Each new process group gets a new epoch.** A TorchElastic re-rendezvous or
  a replaced pod builds a new process group, and with it a new incarnation and
  a new epoch. Two incarnations of the same attempt number are therefore
  fenced from each other, which the file fence cannot do.

### 4.2 Publish

Rank 0, after the manifest is written (where `_publish` runs today):

1. **The file EPOCH check, unchanged.** It is cheap and local, and it is a
   second line of defence when the ledger is unreachable for one side (§4.5,
   case 3).
2. **`PublishMlCheckpoint(run_id, phase_key, step, attempt, epoch,
incarnation, manifest_digest, tier, uri, bytes, world_size)`.** In one
   transaction:

   - lock the phase row;
   - **if `epoch ≠ current_epoch`, the incarnation is not
     `current_incarnation`, or `attempt < superseded_below`:** insert a
     `refused` row and answer `FailedPrecondition`, reason `attempt_fenced`,
     with the current epoch;
   - **if a `published` row exists for the step with the same manifest digest
     and epoch:** answer OK. This is an idempotent retry;
   - **if one exists with a different manifest digest or epoch:** answer
     `FailedPrecondition`, reason `checkpoint_step_published`;
   - **otherwise:** insert `published`.

   The row lock serialises Begin and Publish on a phase, so "the epoch is
   current" and "the publish is recorded" are one atomic step. Requiring the
   incarnation as well as the epoch keeps a restored database honest: after a
   point-in-time restore, `current_epoch` can repeat a number that was already
   handed out, but not with the same random incarnation.

3. **Then the exclusive create of `published/step-<k>.json`, as today.** The
   file is now a local cache of the ledger's decision. Resume reads the
   ledger first (§4.1), and reads the file only in degraded mode.
4. **An `attempt_fenced` answer** sets `ml.checkpoint.fenced = true` and raises
   `StaleAttemptError` (or logs, per `on_stale`), exactly as a file-fenced save
   does today. The orphaned files stay under their incarnation-specific
   prefix (§2) and are never resumed from.

### 4.3 When the control plane is unreachable

The ledger must never stop training. A publish is off the step's critical path
(the shards are already durable), and the SDK bounds every wait.

| Situation                                                                                                                | What the SDK does                                                                                                                                                                                                                                                                                                                                            |
| ------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| No ledger configured (no URL or no token file)                                                                           | Today's file fence. No warning.                                                                                                                                                                                                                                                                                                                              |
| Begin fails: timeout, 5xx, `Unavailable`, `Unimplemented` from an older control plane, `ResourceExhausted`, not entitled | Retry with jittered backoff for at most `FORGE_ML_LEDGER_TIMEOUT` (default 30s). Then continue **degraded**: raise the file `EPOCH` as today, log one warning naming the cause, and retry Begin before each later publish. A Begin that later succeeds makes the attempt fenced from then on, and one answered `attempt_superseded` makes the attempt stale. |
| Publish fails the same ways                                                                                              | Retry within the same budget, keeping the same idempotency key. Then publish through the file fence and write `pending/step-<k>.json` (the claim). At the next ledger contact, the SDK reports each pending claim as `PublishMlCheckpoint{fence = FILE}`.                                                                                                    |
| A file-fenced claim reaches the ledger                                                                                   | Recorded `published`, `fence = file`, when its attempt is still the newest that has begun. Otherwise recorded `orphaned`. A claim from an attempt already known to be superseded never becomes resumable.                                                                                                                                                    |
| `FORGE_ML_LEDGER=required`                                                                                               | No fallback. The checkpoint is left unpublished (`LedgerUnavailableError`, a `CheckpointError`), and training continues to the next save (decision 3).                                                                                                                                                                                                       |
| `FORGE_ML_LEDGER=off`                                                                                                    | The file fence alone, even when a ledger is configured.                                                                                                                                                                                                                                                                                                      |

Every save's span carries `ml.checkpoint.fence` (`ledger`, `file` or `none`),
so a degraded run is visible in its traces. Once its claims reconcile, it is
visible in the console as unfenced checkpoints.

### 4.4 The control plane's own write: supersession from inventory

When attempt _n+1_ cannot reach the ledger but attempt _n_ (stale) can, the
ledger would still accept _n_'s publish. A worker,
`internal/workers/ml_ledger_reconciler` (shaped like `ml_findings_evaluator`),
closes that gap:

- For each org with a ledger-tracked run that is not final, it runs
  `mltraining.Collect` on a short interval.
- When inventory shows pods of a JobSet restart attempt above `max_attempt`,
  it raises `ml_run_phases.superseded_below` to that number. From then on,
  attempt _n_'s publishes are refused even though attempt _n+1_ never called
  Begin. The gap is bounded by inventory latency (the collector's watch, plus
  ingest, plus the worker's interval), not by the stale attempt.
- It **finalizes** attempts that have ended. It writes `end_reason`,
  `end_detail`, `ended_at`, steps and `steps_lost` once, from the same
  classifier `Assemble` uses, with the SDK's exit evidence as an input.
- It writes nothing else. It never creates runs, so the ledger holds only runs
  an SDK or a launch registered (decision 5).

### 4.5 Partitions and clocks

| Case                                                                               | Outcome                                                                                                                                                                                                                                                                                |
| ---------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 1. A stale attempt (`SIGSTOP`, a partitioned node) wakes, and can reach the ledger | Refused atomically: `attempt_fenced`. **The guarantee this proposal adds.**                                                                                                                                                                                                            |
| 2. The stale attempt cannot reach the ledger, but shares the filesystem            | The file fence applies, as today (best-effort, the TOCTOU window). Its claim reconciles as `orphaned`, because a newer attempt has begun. Resume, which reads the ledger, never picks it.                                                                                              |
| 3. The new attempt cannot reach the ledger; the stale one can                      | The stale one passes the ledger, then fails the file `EPOCH` check, which happens before the ledger call (§4.2 step 1), on a shared filesystem. Server-side, the reconciler's supersession (§4.4) closes the gap within the inventory latency.                                         |
| 4. The ledger accepted, and the response was lost                                  | The retry carries the same `(step, manifest_digest, epoch)` and answers OK.                                                                                                                                                                                                            |
| 5. The ledger accepted, then the file record could not be written                  | The checkpoint is published. Resume reads the ledger. The next ledger contact does not re-create the file; the console shows it as published.                                                                                                                                          |
| 6. The control plane is down for hours                                             | Training continues and publishes through the file fence. Claims reconcile on recovery. Nothing blocks.                                                                                                                                                                                 |
| 7. A run moves to another cluster (multi-cluster, on hold)                         | Same run id, a new attempt and epoch. The fence works across clusters because it is not in any one cluster.                                                                                                                                                                            |
| 8. Point-in-time restore of control-plane Postgres                                 | Epochs may repeat numerically, but a publish must also match the random incarnation (§4.2). An attempt begun after the restore point re-Begins: its incarnation is unknown, so it gets a fresh epoch.                                                                                  |
| Clocks                                                                             | No decision reads a clock. Epochs are integers compared under a row lock. Every stored time is the server's `now()`. Client times (`created_at` in a manifest) are informational. SDK timeouts use `time.monotonic()`. Skew between pods, nodes and the control plane changes nothing. |

## 5. Who writes, and how they authenticate

### 5.1 Writers

| Writer                                                | Writes                                                  | Credential                                               |
| ----------------------------------------------------- | ------------------------------------------------------- | -------------------------------------------------------- |
| The SDK, rank 0 only                                  | `BeginMlAttempt`, `PublishMlCheckpoint`, `EndMlAttempt` | `ml:ledger`, bound to one environment                    |
| `ml_ledger_reconciler`                                | `superseded_below`; attempt finalization                | In-process (no RPC)                                      |
| `forge ml run` / `fork` / `model push` (later phases) | Launched runs, `initialized_from`, `produced`           | The person's session or a scoped token, designed with E4 |

Other ranks never call the ledger, so the request rate is per run, not per GPU.

### 5.2 The pod's credential (decision 1)

- **The scope.** A new scope, `ml:ledger`, in forge `pkg/accesstoken`. Its
  class is `ClassStandard`, it is in no bundle, and it can be bound to one
  environment.
  - **What it permits:** the three ledger write RPCs, and nothing else.
  - **What it does not:** no reads, no launches, and no other ML rpc. It
    implies nothing, and nothing implies it.
  - **Database:** control-plane widens `ck_cp_access_tokens_scopes` with
    `forge db migration new --closed-set ck_cp_access_tokens_scopes` on the pin
    that brings it.
- **The secret kind.** A new `forge.ControlPlaneSecret` kind, `ml_ledger_token`,
  added to `CONTROL_PLANE_SECRET_KINDS` (`kcl/base.k:137`) with keys `token`
  and `url`. The control plane mints an `ml:ledger` token bound to the Secret's
  environment, delivers it by push (or store), and renews it before it expires,
  exactly as it does `telemetry_token` (`internal/telemetrydelivery`).
- **Who gets it.** Unlike `telemetry_token`, it is **not** mounted into every
  workload. A workload gets it only when it names the secret.
  - **Raw objects:** forge injects no env into a raw TrainJob in
    `forge.Manifests`, and the training skill's runtime adds the volume and two
    variables.
  - **Later:** `forge.Training` (E4) wires them when the template declares
    `ledger = True`.
- **Start anywhere.** Without a connected cluster, a team mints the token
  itself and stores it in its own Secret:
  `reliant forge cloud token create --scopes ml:ledger --bind-env <env-id>`
  (`docs/changes.md` documents the same flow for `changes:read`).
- **The endpoint.** The control plane's public API. The OTel gateway cannot
  serve it, because it is a collector and its edge routes only the OTLP paths
  (§1.4). Egress from the training namespace to the API host is the one network
  requirement. It is the same class of egress the telemetry export already
  needs, and the skill names both.

### 5.3 Rate limits, bounds and idempotency

- **Rate limits.** An `obsratelimit` bucket keyed by `(token, run)`: Begin
  10/min with burst 10, Publish 60/min with burst 20, End 10/min. Past it, the
  answer is `ResourceExhausted`, which the SDK treats as unreachable (§4.3).
  Per org there is a ceiling of 1,000 active runs (a run is active when not
  every attempt is final).
- **Request bounds:** ids at most 256 bytes, URIs at most 2,048, digests
  matching `^sha256:[0-9a-f]{64}$`, `attempt` 1–1,000,000, `step` 0–2⁶²,
  `world_size` 1–1,048,576.
- **Row caps:** epochs, and refused and orphaned rows, per §3.1. A request past
  a bound is `InvalidArgument`.
- **Idempotency keys:** Begin by `incarnation`; Publish by
  `(step, manifest_digest, epoch)`; End by `(epoch, exit_kind)`. Every write is
  safe to retry.

## 6. Public surfaces (all additive)

| Surface                 | Addition                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   |
| ----------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| control-plane proto     | **The service:** `proto/services/ml_training_ledger/v1`, `MlTrainingLedgerService` version 1.0.0, with:<br>`BeginMlAttempt`;<br>`PublishMlCheckpoint`;<br>`EndMlAttempt`.<br>**Rules:** all three are machine-callable, the org comes from the credential, and they need `ml:ledger` plus the `ml` entitlement.<br>**Refusals:** reasons on `FailedPrecondition`: `attempt_superseded`, `attempt_fenced`, `checkpoint_step_published`.<br>**`MlEarlyAccessService` additions:** `MlAttempt.epoch` (int64); `MlCheckpoint.fence` (new enum `MlCheckpointFence`: UNSPECIFIED, LEDGER, FILE); `MlCheckpointStatus` values `ML_CHECKPOINT_STATUS_REFUSED` and `ML_CHECKPOINT_STATUS_ORPHANED`. |
| forge `pkg/accesstoken` | `ScopeMLLedger = "ml:ledger"`, with its catalog row.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| forge KCL               | `CONTROL_PLANE_SECRET_KINDS["ml_ledger_token"] = ["token", "url"]`, and the mount constants beside `CONTROL_PLANE_OTLP_DIR`.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               |
| SDK environment         | `FORGE_ML_LEDGER_URL`: the control plane's base URL.<br>`FORGE_ML_LEDGER_TOKEN_FILE`: re-read on every call, so a renewed token is picked up with no restart.<br>`FORGE_ML_LEDGER`: `auto` (default), `required` or `off`.<br>`FORGE_ML_LEDGER_TIMEOUT`: seconds, default 30.                                                                                                                                                                                                                                                                                                                                                                                                              |
| SDK API                 | `train.init(..., ledger="auto"\|"required"\|"off")` overrides the env.<br>`SaveResult.fence` is `"ledger"`, `"file"` or `None`.<br>`CheckpointStore.epoch()` keeps meaning the file `EPOCH`; a new `CheckpointStore.ledger_epoch` is `Optional[int]`.<br>`LedgerUnavailableError(CheckpointError)` is raised only under `required`.<br>`StaleAttemptError` is unchanged: a ledger refusal raises it as a file refusal does.                                                                                                                                                                                                                                                                |
| Telemetry               | Span attributes `ml.checkpoint.fence` and `ml.attempt.epoch`, within the `ml.*` names reliant-for-ml §3 item 2 reserves for runs, attempts and checkpoints.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                |
| Activity events         | `ml.attempt.started`, emitted when Begin inserts a new attempt.<br>`ml.checkpoint.durable`, emitted on a publish.<br>`ml.checkpoint.failed` with `reason = fenced`, emitted on a refusal.<br>All three come from reliant-for-ml §5.1's list. Detail keys are added to, never changed.                                                                                                                                                                                                                                                                                                                                                                                                      |

**How the SDK speaks to the ledger.** The SDK speaks Connect's JSON protocol
(an HTTP POST of JSON) through `urllib.request` from the standard library, so
it adds no dependency. The SDK is otherwise a thin helper over
opentelemetry-python with "no transport or client of its own" (decision 26,
amended). Three calls to one service is the smallest client that can make a
fence atomic, but it is still a client, so it is decision 2.

## 7. Alternatives considered

### 7.1 Fence through the object store's conditional writes

**The case for it:**

- S3 (since 2024), GCS and Azure Blob all offer conditional writes:
  `If-None-Match: *` for create-once, and `If-Match` on an ETag or
  `ifGenerationMatch` for compare-and-swap.
- A single `fence.json` object holding `{epoch, incarnation}` is a
  linearizable register. Begin would be a CAS that increments it, and publish a
  CAS that re-writes it unchanged, conditioned on the ETag the attempt read,
  followed by a create-once of the publish record.
- It needs no control plane, no new credential and no egress. Its availability
  is the storage's own, which the checkpoint already depends on.

**Why it is not the primary fence:**

- **It cannot fence a shared POSIX filesystem,** the tier the SDK and the e2e
  use today, and the one in which the TOCTOU exists.
- **Semantics differ by store** (MinIO and other S3-compatible stores vary;
  verify per store). The fence would become store-specific code, against
  forge's "never stand in for another tool".
- **Two objects are not one transaction.** The re-write CAS proves the epoch
  was current at that instant, but the publish record is a second write. It is
  safe only because a stale attempt cannot also win the re-write, which is a
  subtler argument to keep correct than a row lock.
- **It produces no record.** The table of decision 25 is needed anyway, for
  attempt history, MTBF, lineage and launches. The store fence would then be a
  second source of truth for "what is published", and the two could disagree.

**Kept as:** a later improvement of the _degraded_ path for object tiers. With
no ledger reachable, a create-once publish record is strictly better than the
file check. It is not in this rollout.

### 7.2 A Kubernetes Lease (etcd) per run

**The case for it:**

- A `coordination.k8s.io/v1` Lease, or any object updated with
  `resourceVersion` preconditions, is a correct CAS register inside a cluster.
- It needs no egress, no Reliant availability and no new Reliant credential.
- It is the natural fence for an air-gapped team.

**Why it is not the primary fence:**

- **Every training pod needs Kubernetes RBAC to update Leases in its namespace,** which
  is broader than writing its own run: any pod with it can steal any run's
  fence.
- **It is per cluster,** while the run's identity is not (multi-cluster is on
  hold, but the run hierarchy already says an attempt can move).
- **It disappears with the namespace,** so it is not a durable record.
- **The control plane would see it only through inventory,** which is too late
  to be the decision.

**Kept as:** an option for teams with no egress, declared per template, after
a design partner asks for it.

### 7.3 Keep the file fence

**The case for it:** it is simple and has no network.

**Why it is not enough:**

- The TOCTOU is real: the docstring itself says so.
- Advisory locks are unreliable on many NFS deployments and absent on object
  stores.
- It cannot separate two incarnations of the same attempt number (§1.2).
- It leaves no durable record.

**Kept as:** the degraded path, and the first of two checks on every publish.

### 7.4 Accept the telemetry JWT for ledger RPCs

**The case for it:** the token is already delivered, renewed and revocable,
and the gateway already authenticates it.

**Why not:**

- It is in **every** workload of the namespace (§1.4), so any web pod could
  steal a run's fence.
- Its audience is `otlp`. Accepting it on an RPC widens an ingest-only
  credential into a write API, and confuses audiences.
- The edge would need a non-OTLP route.

This is option (b) of decision 1.

### 7.5 Exchange the pod's projected ServiceAccount token

**The case for it:**

- A pod presents its projected ServiceAccount token, with audience the control
  plane. The control plane verifies it by `TokenReview` through the
  connected-cluster credential, as the federated CI exchange verifies a GitHub
  ID token (`internal/accesstoken/federated.go:15-36`), and mints an `ml:ledger`
  token for at most 1 hour.
- No long-lived secret is in the cluster.
- The token names the pod's ServiceAccount and namespace, which Begin could
  check against the run's JobSet. That check is the real defence against fence
  stealing (§8).

**Why not first:**

- It needs the control plane to reach the cluster's API at Begin time. That is
  the reachability decision 24 rejected for remediation, and it adds a third
  party to the partition table.
- It needs `create tokenreviews` added to the connected-cluster RBAC.
- It does not work for a team that is not connected.

This is option (c) of decision 1, recommended as the hardening step after (a).

### 7.6 Derive the fence from inventory alone

The reconciler's supersession (§4.4) without any SDK call: the control plane
would mark an attempt stale when inventory shows a newer one. It is
asynchronous, with seconds to minutes of inventory latency, so it cannot refuse
a publish atomically. It is kept as the complement of Begin, not a replacement.

## 8. Security

- **Tenancy.**
  - Every row carries `org_id`, taken from the token row
    (`auth.MachinePrincipal.OrgID`), never from the request.
  - Primary keys include `org_id`, so one org cannot claim, read or fence
    another's run id, even knowing its JobSet UID.
  - The environment binding confines a token to runs recorded in its
    environment. A Begin naming a run that is recorded in another environment
    is `PermissionDenied`.
- **What a leaked `ml:ledger` token can do:**
  - It can create runs in its environment (bounded by the rate limits and the
    active-run ceiling).
  - It can **steal a run's fence** by beginning a higher attempt number, which
    makes the legitimate attempt's publishes refused (availability loss).
  - It can also **poison checkpoints**: with that epoch it can publish an
    attacker-chosen storage URI and matching manifest digest for an unpublished
    step. If those files are reachable by the training workload, resume can
    select attacker-controlled state. A digest records content identity, not
    provenance; even verifying it on resume does not establish that legitimate
    training produced the checkpoint. This is an integrity exposure and can
    lead to unsafe deserialization or code execution if the loader accepts
    executable checkpoint formats.
  - **Decided (decision 8, option c): resume is bound to the run's own
    storage.** The ledger rejects a publish URI outside the checkpoint root
    the attempt declared at Begin, and the SDK resumes from a ledger-published
    checkpoint only when its URI lies inside its own `FORGE_CHECKPOINT_ROOT`
    and the manifest digest and every shard's sha256 match; anything else is
    refused, logged, and resume falls back to the newest checkpoint that
    passes. Poisoning then needs write access to the run's storage, not just
    the token. A stolen token's scope still covers other runs in the same
    environment for availability: it can steal a fence, or point resume at
    genuine but stale state.
  - Partial mitigations (not a provenance guarantee):
    - the token is mounted only into declared training workloads;
    - every Begin is an activity event naming the token and holder;
    - the reconciler can flag a Begin whose attempt number no inventory JobSet
      has;
    - decision 1(c) would restrict who can Begin, but does not by itself prove
      the provenance of the URI or checkpoint contents submitted by that pod.
- **Inputs.** The ledger never reads checkpoint storage and never dereferences
  a URI. Digests are validated by pattern, sizes are bounded (§5.3), and every
  string is length-capped and stored as data.
- **No customer data.** The ledger stores ids, steps, digests and URIs, never
  weights or data (reliant-for-ml §8). A URI can name a bucket, as
  `ml_eval_runs.samples_uri` already does.
- **Reads are unchanged.** `ListMlRuns` and `GetMlRun` stay human-only and
  entitlement-gated, so "monitoring requires sign-in" holds. The ledger token
  reads nothing back except its own Begin answer: its epoch and a resume step.
- **Entitlement.** A write from an org without `ml` is
  `PermissionDenied FEATURE_NOT_ENTITLED`, which the SDK treats as unreachable
  and degrades from, warning once.
- **Revocation.** Revoking or rotating the token in the org's token list takes
  effect at the next call, because the SDK re-reads the file each time. A
  revoked token degrades the run; it does not crash it.

## 9. Owner decisions

Decisions 1–7 were decided on 2026-12-09: the owner accepted every
recommendation below ([Settled](#settled-owner-2026-12-09) records them). The
options weighed are kept for the record. Decision 8 was decided the same day,
on option (c), below.

| #   | Decision                                        | Options                                                                                                                                                                                                                                                                                                                                                                                                                                       | Recommendation                                                                                                                                                                                                                                                                                                                                                     |
| --- | ----------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| 1   | The training pod's credential                   | (a) a new `ml:ledger` scope on an env-bound `rlat_` token, delivered as a new `forge.ControlPlaneSecret` kind `ml_ledger_token` and mounted only into workloads that declare it; (b) accept the existing telemetry JWT on the ledger RPCs; (c) exchange the pod's projected ServiceAccount token, verified by `TokenReview` through the connected-cluster credential, for a short-lived `ml:ledger` token.                                    | (a) now, (c) as the hardening step after it. (a) reuses the access-token, delivery and renewal machinery that exists and works without a connected cluster. (b) puts the fence in every pod of the namespace and turns an ingest-only credential into a write credential. (c) is the best binding, but needs the control plane to reach the cluster at Begin time. |
| 2   | How the SDK calls the ledger                    | (a) a minimal Connect-JSON client on the Python standard library (`urllib`) for the three RPCs, active only when a ledger is configured: a narrow amendment to decision 26's "no transport or client of its own"; (b) a forge-rendered sidecar holding the token, which the SDK calls on localhost; (c) no synchronous call: report publishes as OTel records and fence asynchronously from inventory.                                        | (a). An atomic fence needs a synchronous answer, so (c) cannot be one, and (b) still needs a client in the SDK plus a container in every training pod. Three stdlib calls add no dependency, and an SDK with no ledger configured is unchanged.                                                                                                                    |
| 3   | Behaviour when the control plane is unreachable | (a) retry within a bound (30s by default), then fall back to the file fence, record the checkpoint as unfenced and reconcile later; `FORGE_ML_LEDGER=required` opts into strict; (b) always strict: leave the checkpoint unpublished until the ledger answers; (c) always fall back, with no strict option.                                                                                                                                   | (a). Training never blocks, the degraded checkpoints are visible as unfenced, and a team for whom an unfenced checkpoint is worse than none can say so in one variable. (b) turns a Reliant outage into lost checkpoints for every customer; (c) leaves the strict team without a choice.                                                                          |
| 4   | Where the write RPCs live                       | (a) a new `MlTrainingLedgerService` at version 1.0.0, machine-callable; (b) three more rpcs on `MlEarlyAccessService`; (c) wait for the real `MlService` the early-access service says will replace it.                                                                                                                                                                                                                                       | (a). `MlEarlyAccessService` is human-only by contract and unreleased, so its shape may still change; the SDK needs a surface that is stable under semver from its first release. (c) blocks fencing on a redesign nobody has scheduled.                                                                                                                            |
| 5   | What the ledger stores, and who writes it       | (a) derived while live, recorded when final: the ledger owns identity, epochs, publishes and lineage; inventory owns live state; the reconciler writes each attempt's end reason once, when it is final; only SDK- or launch-registered runs get rows; (b) materialize every observed run and attempt continuously from inventory; (c) never materialize: merge the ledger at read time only, and keep end reasons only as long as telemetry. | (a). One writer per field, history that outlives ClickHouse retention for MTBF and goodput, and no write load for jobs nobody instrumented. (b) duplicates live state in two stores that can disagree; (c) loses attempt history when the telemetry expires.                                                                                                       |
| 6   | Supersession from inventory                     | (a) the reconciler raises a phase's `superseded_below` when inventory shows a newer JobSet restart attempt, so a stale attempt is refused even when the new one could not reach the ledger; (b) only `BeginMlAttempt` advances the fence.                                                                                                                                                                                                     | (a), in its own slice after the core. It is the only server-side answer to partition case 3. It moves the fence on evidence the control plane already reads, and it can only refuse, never publish.                                                                                                                                                                |
| 7   | Resuming from an unfenced checkpoint            | (a) the newest published checkpoint wins whether it was fenced by the ledger or the file, with a file-fenced claim from an already-superseded attempt recorded as orphaned and never resumable; (b) prefer the newest ledger-fenced checkpoint, and use an unfenced one only when there is no fenced one; (c) never resume from an unfenced checkpoint while a ledger is in use.                                                              | (a). An unfenced checkpoint that reaches the ledger from the newest attempt is exactly as safe as every checkpoint is today, and refusing it costs real steps. The orphan rule keeps out the one claim known to be stale. (c) makes a control-plane outage cost a run its progress.                                                                                |

### Decision 8: checkpoint provenance (decided 2026-12-09, option c)

The environment-token design permits checkpoint poisoning and potentially
unsafe deserialization after token theft (§8). The options put to the owner:

- **(a)** accept that integrity exposure for this rollout: small, but every
  holder of the environment token is trusted for checkpoint integrity;
- **(b)** require an independently reviewed mechanism that binds publishes to
  legitimate workload output and storage before implementation: delays the
  ledger, and must also cover disconnected teams and degraded publishes;
- **(c)** bind resume to the run's own storage now: the SDK resumes from a
  ledger-published checkpoint only when its URI lies inside the run's own
  `FORGE_CHECKPOINT_ROOT` and the manifest digest and every shard's sha256
  match, otherwise refuses it, logs it and falls back to the newest checkpoint
  that passes; the ledger rejects a publish URI outside the root the attempt
  declared at Begin.

**Decided (owner, 2026-12-09 21:17Z): (c).** Poisoning then needs write access
to the run's storage, a stronger compromise than holding the token; a stolen
token alone is reduced to availability loss or resuming from genuine but stale
state. A reviewed provenance design (b) remains possible later, additively.

## 10. Rollout

Each slice is additive and lands alone. The SDK's ledger path is inert until
both a URL and a token file are present. A control plane without the service
answers `Unimplemented`, and the SDK falls back. Every schema change is
expand-only, so the previous release keeps working while the next rolls out.

1. **forge: the scope and the secret kind.**
   - `ScopeMLLedger` and its catalog row in `pkg/accesstoken`, bindable to
     `ResourceEnvironment`, with the catalog's own tests (class, bundle, no
     implication).
   - `ml_ledger_token` in `CONTROL_PLANE_SECRET_KINDS`, plus a KCL positive
     test declaring it and asserting it is mounted only into the workload that
     names it.
   - It reaches control-plane through the pin train (both repos pin forge
     v1.31.16 today), so slice 2 waits for that pin or stacks on it.
2. **control-plane: the ledger store and service.**
   - **Code:** the migrations of §3 with their validate pairs; the
     closed-set migration for `ml:ledger`; `internal/mlledger` (Begin, Publish
     and End as `RunTx(orm.Serializable)` transactions);
     `MlTrainingLedgerService` handlers with the credential, entitlement, rate
     and bound checks; delivery of `ml_ledger_token` beside
     `telemetrydelivery`.
   - **Tests on testkit's real Postgres:**
     - 32 goroutines publish the same step with current and stale epochs, and
       exactly one `published` row results;
     - Begin and Publish interleave on one phase, and no publish carrying the
       old epoch commits after a newer Begin;
     - retries with the same key are idempotent;
     - a restore is simulated by resetting `current_epoch`, and a stale publish
       is still refused by its incarnation;
     - a token from another org or environment is refused;
     - the caps hold.
   - The concurrency tests call `testlane.Slow`.
3. **forge SDK: the ledger client and the publish path.**
   - **Code:** the stdlib Connect-JSON client; Begin at store construction,
     with the epoch broadcast; the two-check publish (§4.2); degradation, the
     pending claims and their reconciliation; `SaveResult.fence`, the
     `ledger=` setting and the span attributes.
   - **Tests** run in pytest against a fake ledger on `http.server` in a
     thread, which refuses, times out, returns 5xx, returns `Unimplemented`
     and drops responses after committing. They cover:
     - fenced and degraded saves;
     - reconciliation to `published` and to `orphaned`;
     - `required` mode;
     - a replacement process group with the **same attempt number** saves step
       k after its predecessor reserved shards and wrote only some shards and
       `.done` markers, without completing its manifest. Assert distinct
       incarnation prefixes, a successful replacement save with all ranks'
       replacement shards (no predecessor markers consumed), and a published
       URI and manifest naming only the replacement's files. Leave the old
       files intact and verify its resumed publish is fenced. Repeat with Begin
       unavailable to verify storage isolation also holds in degraded mode
       (without claiming a ledger fence for that mode);
     - that no ledger configured changes nothing, byte for byte, in the
       checkpoint directory.
4. **control-plane: reads.** `mltraining.Overlay`; ledger-only runs in
   `ListMlRuns` and `GetMlRun`; the additive proto fields; checkpoint status
   from the ledger for ledger-tracked runs. Tests are fixture-driven
   (`fixture_test.go`), plus the recorded JSON in `e2e/ml_training/testdata/`
   that reliant's console tests consume.
5. **control-plane: `ml_ledger_reconciler`.** Supersession from inventory
   (decision 6) and attempt finalization. Tests run the worker over a recorded
   snapshot with a newer restart attempt and assert the publish refusal.
6. **k3d e2e: the stale attempt is fenced** (golden-path step 4, "plan slice
   T"). The test extends control-plane `e2e/ml_training`, which already deletes
   a rank's pod mid-run (`ml_training_e2e_test.go:120-127`).
   - **Setup:**
     - The test serves `MlTrainingLedgerService` from the test process on the
       host, reached from pods at `host.k3d.internal`. Its real Postgres comes
       from testkit.
     - The ledger token is written into an `ml_ledger_token` Secret, and the
       runtime mounts it.
   - **The stale writer:**
     - A `zombie` pod in the train namespace runs the same SDK image with
       `FORGE_RUN` set to the JobSet's uid, `FORGE_ATTEMPT=1`, world size 1, the
       shared `/ckpt` hostPath and the ledger token. It saves a step every few
       seconds.
     - Once it has begun (epoch 1), the test sends `SIGSTOP` to its process
       from the k3d node container (`docker exec <node> kill -STOP <pid>`).
     - The test then deletes a rank of the real attempt so JobSet restarts it.
       This must happen after attempt 2 has begun and published at least once.
     - Then the test sends `SIGCONT` to the zombie.
   - **Assertions:**
     - the zombie's next publish is refused: a `refused` row with reason
       `attempt_fenced`, and the span `ml.checkpoint.fenced = true`;
     - no publish record under `published/` names attempt 1 after attempt 2's
       Begin;
     - attempt 2 resumes from the checkpoint the ledger handed out and the
       TrainJob completes;
     - `GetMlRun` shows the refused checkpoint and the attempts' epochs.
   - **A second case:** a NetworkPolicy that denies egress to the host ledger
     for the run's pods. Training completes, its checkpoints carry
     `fence = file`, and after the policy is removed they reconcile.
   - It runs under the existing `ML_TRAINING_E2E=1` gate and in
     `scripts/e2e-nightly.sh`.
7. **The training skill.** The runtime gains the volume and the two
   variables, with the token-minting recipe for clusters that are not
   connected. A `positive_ml_training_template.k` assertion covers the mount.

**Later, not in this proposal:**

- **The projected ServiceAccount token exchange** (decision 1(c)).
- **Object-store conditional publish** for the degraded path (§7.1).
- **The Lease fence** for teams with no egress (§7.2).
- **What depends on launches (E4):** launch-minted run ids and their
  `FORGE_RUN` rendering, the `initialized_from` and `produced` edges, and
  retention of orphaned checkpoint files.

**Recovery.** Every slice rolls forward.

- **A wrong refusal** is a fix to one transaction. Meanwhile
  `FORGE_ML_LEDGER=off` returns any run to today's file fence with one
  variable.
- **A wrong overlay** is a fix to one pure function, and the derived view
  underneath it is unchanged.
- **The tables are additive.** Nothing in the previous release reads them.
