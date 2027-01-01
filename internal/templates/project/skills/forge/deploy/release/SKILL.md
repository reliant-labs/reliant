---
name: deploy/release
description: What `forge env deploy <env>` does end to end — the two forms (ship this checkout vs deploy a named release), the confirm gate and exit 5, what the plan diffs against, scoped deploys, where releases are recorded (control plane vs machine ledger, FORGE_LEDGER=machine), the live preflight, pre-rollout migrations, and verify + recover: roll back to an earlier release (BEHIND, bounded by rollback floors) or roll forward with a fix.
keywords:
  - rollback
  - roll back a deploy
  - revert a deploy
  - deploy an older release
---

# Deploying a release

## Two forms, and the difference is whether you name a version

```
forge env deploy prod             # SHIP THIS CHECKOUT: build → push → cut → plan → confirm → apply → wait
forge env deploy prod --yes       # the same, in CI: "I read the plan" (no TTY to prompt on)
forge env deploy prod v1.7.1      # deploy a release that already exists; builds nothing
forge env deploy prod --dry-run   # render/print without applying
forge env deploy prod v1.7.1 --target item   # one workload of a release that exists
```

With NO
version, deploy does all the deployment bits: it builds the env's artifacts at
the current checkout exactly as `forge env build` does, pushes them, cuts a
release named `<YYYYMMDD>.<HHMMSS>-<tree12>` for this tree, records the shape,
plans, confirms, then promotes and waits. If a release already holds this
checkout — whatever it is named, including one `forge env build --release` cut
— it is deployed and NOTHING is built: it must record this clean tree and this
forge version, cover every artifact the env declares, and still resolve every
image it pins. The first line says which: `reusing release <v>` or
`cutting new release <v> because …`. Naming a version builds
nothing — it deploys a release that is already cut, which is also how you make
a spec-change deploy: name the version the env already runs. A version nobody
cut errors with `forge env deploy <env>` as the fix, never `--no-build`.
A cut that pushed and died before its record: re-run it (`deploy/interrupted-cut`).

## Nothing is written until you confirm

A promotion IS the deploy — the
converger picks it up within minutes — so the plan is printed and approved
BEFORE the write. Three ways through the gate: **interactively**, where the
default is no; **`--yes` in CI**, meaning "I read the plan" (the plan is still
printed into the job log above the write); and **`--plan-only`**, the first
stage of a two-stage pipeline. With no terminal and no `--yes` the command
refuses with exit **5** (`plan_unconfirmed`), having built, pushed and cut but
written no promotion — so approving it afterwards needs no rebuild. A CI deploy
missing `--yes` is the most common cause of exit 5.

**The plan diffs against the last SUCCEEDED apply, never the declaration**,
and whoever applies the env computes it: the control plane for an env it
converges, forge for one it applies itself (a file-ledger env, or a
`forge.ControlPlane` env that `converges nothing`). Every successful apply
records the bundle it shipped, so an unchanged config plans clean. Reading a
plan — `object_removed`, field paths, secret presence, `no recorded config`:
`deploy/plan`.

**A scoped deploy needs a release.** `--frontends-only` and `--target` ship
part of the env, so forge refuses them when no version is named: a no-version
deploy cuts a release over every artifact, and cutting one that ships only
some would record a release that does not describe what is running. Name the
version (`forge env deploy prod v1.7.1 --frontends-only`) or deploy
everything. `--dry-run` / `--explain` cut nothing and are unaffected.

`build` and `deploy` also record that shape on the control plane, so a console
can read an env with no daemon online.

## Where releases and promotions are recorded

An env declaring
`forge.ControlPlane` records on that control plane; every other env in this
machine's ledger (`$FORGE_LEDGER_HOME`, default `~/.forge/ledger`).
`forge ledger where <env>` says which, and why. A hermetic script or test that
renders or imports a real env sets **`FORGE_LEDGER=machine`**: every forge it
starts stays off the declared control plane, and `forge ledger where <env>
--json` reports `"override": "FORGE_LEDGER=machine"` to assert it.
`$FORGE_LEDGER_HOME` alone only relocates the machine ledger — a declared env
still reads and writes its control plane. Control plane down: `deploy/offline-ledger`.

## What a release records

Every image by digest, every npm package and Go module the project
publishes, and every FILE a build declares in `outputs` (sha256 + size +
platform, keyed `<workload>/<path>`; `deploy/build`). A files-only
`forge.BuildOnly` workload (no `image`) ships no image, so nothing about it
is deployed: the release names its bytes, and a cut whose declared output
matched no file is refused. `forge env releases show <env> <v>` lists a
release's files and where forge kept a copy of each (`COPY`: the platform
registry for a control-plane env, else this machine's ledger), which is what
lets a later deploy of the release, a rollback included, hand a hook the same
bytes from any checkout (`deploy/external/rollback`). Publishing them is your build's
or CI's job.

It also records the commits it adds over the release it was cut after, and
the pull requests those commits' subjects name as GitHub writes them (a
squash title's `(#123)`, `Merge pull request #123 from …`), read from git with
no network call (`deploy/delivery-policy/dora`).

A release that ships a separately versioned product records that product's
version as evidence: `forge env build <env> --release v1.59.1-rc.1
--component-version reliant=v1.60.0` (repeatable; also on `forge release
record`). `forge env releases list|at|show` show the pair, `v1.59.1-rc.1
(reliant v1.60.0)`, and `--json` carries `component_versions`. It is not the
release's identity: a re-cut differing only in it is a retry, and a recorded
value is never replaced.

### Models

A model is a release artifact too, by digest. Push its directory as a
ModelPack (one OCI layer per file; pickle formats warn, prefer safetensors)
and declare the printed reference:

```bash
forge ml model push ./out/support-assistant --name support-assistant \
  --repository registry.example/acme/models/support-assistant   # prints ...@sha256:<digest>
```

```kcl
models = [forge.Model {
    name = "support-assistant"
    ref = "registry.example/acme/models/support-assistant@sha256:<digest>"       # the ModelPack: identity
    modelcar = "registry.example/acme/modelcars/support-assistant@sha256:<digest>" # the image KServe runs
}]
manifests = [forge.Manifests {
    name = "support-assistant"
    release_inputs = {"input:support-assistant": "model:support-assistant"}       # resolves to the modelcar
    objects = [_inference_service]                                                # your own InferenceService YAML
}]
```

Both references must be `repository@sha256:…` with no tag: a tag is refused,
never resolved. Every cut verifies both digests in their registries, proves
the modelcar holds exactly the ModelPack's files under `/models` (path, size,
SHA-256, read layer by layer; a dot-file may be extra), refusing the cut on
the first differing file, and records them as `oci` artifacts `<repo>#model:<name>` and
`<repo>#modelcar:<name>` (variant entries, so a model is never pinned onto a
workload image); promotion moves them with the release. The ModelPack is
data, so it records no SBOM (`not_applicable`) and the evidence gates skip it.
The modelcar is an image that runs, so it is evidence-gated like any image:
the cut reads its SBOM from its registry, and `provenance_sbom` and
`vuln_gate` judge it, so under `enforce` a modelcar with no SBOM, never
scanned, or with a blocking finding is refused. Build it on a minimal base
(busybox, distroless) with no fixable critical. A release whose only
change is the model is a snapshot cut of just that group (`forge env build
<env> --release <v> --base-promotion <id> --target support-assistant`):
every other binding carries forward from the base, keeping its origin release. `forge env releases show <env> <v>` and `forge obs
status <env>` print each model's digests (`models` in `--json`).

Serving it on KServe (from the k3d end-to-end run):

- KServe's modelcar pods do not meet forge's default `restricted` Pod Security
  level on the env namespace. Set that namespace to `baseline` through
  `overrides` (its `pod-security.kubernetes.io/enforce` label), or the
  predictor pod is never admitted.
- vLLM on CPU needs `--enforce-eager`. Without it, torch.compile adds about 10
  minutes to startup and the rollout wait times out.

## How each workload ships, and the preflight

Each workload deploys through its runtime: cluster workloads are applied to
the kubectl context the ClusterTarget names (forge refuses when it is
missing rather than using the current one), after a live preflight that
every referenced Secret key and image exists. Hosted workloads publish to
the env's control plane, admitted there under the Restricted profile.

Every refusal that does not depend on the apply runs in that preflight,
BEFORE the promotion is recorded and before anything ships: the Secret/image
check, a pinned env, a frontend that cannot ship (mock build, a forge-owned
dotenv, no `firebase` CLI installed), and what the control plane will converge.
The plan's `converges` line says the last one: `nothing` for an env that
declares `forge.ControlPlane` but binds no tier to it (forge's own apply is
the whole deploy), or its hosted tiers, naming any this deploy publishes for
the first time or leaves unpublished. If a deploy still fails part-way, its
report lists each stage that shipped (`shipped …` / `PARTLY …`); it never
claims nothing shipped once a cluster or frontend host has changed.

## Migrations run BEFORE the rollout

A standalone `kind = "job"` workload is **pre-rollout by default**: `forge env
deploy` applies it and waits for it to COMPLETE before any Deployment in the
same cluster group. If it fails the deploy stops with no workload changed,
printing the exact `kubectl logs` command. The scaffolded `migrate` goes
further — `before = [fw.BEFORE_ALL]` runs it as an initContainer on every
workload, so no new pod serves against an old schema. A job needing this
release's workloads running declares `deployPhase = "post-rollout"`.

A bundle a reconciler (Flux) applies states its order as trees per cluster ×
unit × phase: `deploy/delivery-units`.

## Verify + recover — roll back or roll forward

After every deploy confirm the env runs what it claims: `forge env status
<env>` — bound release, running digests, rollout, health, gates, ledger.
Exit 2 + `ledger BEHIND` = pull first. A deploy or `--wait` that exits 2 naming
a stopped app shipped to all the others: `deploy/lifecycle`.

Two recoveries, both ordinary deploys through the same plan, confirmation and
ledger:

- **Roll back:** `forge env deploy prod <last-good-release>` (`forge env
  releases list prod` names them). The plan labels it `direction BEHIND` and the
  ledger lists it as a rollback. The env's **rollback floors** bound how far back
  it may go: a release below one is refused (`below_rollback_floor`, exit 1)
  before anything is built or written, on the control plane and the machine
  ledger alike — `deploy/rollback-floor`.
- **Roll forward:** `forge env deploy prod` with the fix in the tree, or
  `--plan-only` first to read the plan.

A rollback does not undo the newer release: there are no down migrations, so
its migrations stay applied and the rows it wrote stay written, and the older
code runs on that schema. That is safe when every migration since was
expand-only; a migration that is not declares `-- forge:breaks-rollback`, which
raises a floor so the unsafe rollback is refused instead of attempted. Nothing
rolls back automatically, and there is no provider-level undo (`kubectl rollout
undo`, a platform's "previous deployment"): it would move the target without the
ledger knowing.

A release deploy compare-and-sets against the plan's read: exit **3** = the env
moved meanwhile, nothing written; never retry blind. health_gate_*:
`deploy/delivery-policy`. CI recipe: `forge env deploy --help`.

A failed deploy changes nothing to undo: the pre-rollout gate stops a bad
migration before any workload changes, and a workload that never becomes ready
leaves the previous ReplicaSet serving. What a rollback means for the schema:
`db/deploy-migrations`.

Every cut also records an SBOM per artifact and, when the machine has the vulnerability
database, scans it and prints the verdict; `--no-sbom` skips it. `vuln` has the rest.
