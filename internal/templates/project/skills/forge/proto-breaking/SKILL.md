---
name: proto-breaking
description: Protobuf evolution discipline — deprecate first, reserve removed tags, version-rev for hard breaks, gate breaking changes in CI.
emit: both
---

# Proto Breaking Changes

Protobuf is designed for backward-compatible evolution. Used correctly, you can add fields, deprecate fields, add RPCs, and rename APIs without breaking deployed clients. Used carelessly, a single careless field renumber takes down every consumer that hasn't redeployed. This skill covers the discipline that keeps proto evolution clean: what trips the breaking-change detector, the deprecation flow that ships through it without incident, and the rare hard-break flow when deprecation isn't an option.

## The deprecation flow (the 99% path)

When you need to evolve a field, message, or RPC: deprecate first, ship the new shape alongside, remove the deprecated shape in a later release.

### Step 1 — add the new shape; deprecate the old

```proto
message User {
  string id = 1;
  // Deprecated: use full_name. Remove after 2026-08-01.
  string name = 2 [deprecated = true];
  string full_name = 3;
}
```

Non-breaking by construction: clients that read `name` keep working, clients that read `full_name` start working. Servers populate both fields during the deprecation window.

### Step 2 — migrate callers

Update internal callers (handlers, services, frontends) to write `full_name` and read `full_name`. Leave `name` populated server-side during the window — external clients still depend on it.

### Step 3 — remove the deprecated field (later release)

After the deprecation window, remove the field — but **tombstone the tag and field name**:

```proto
message User {
  string id = 1;
  reserved 2;                    // tombstone the tag — never reuse
  reserved "name";               // tombstone the field name — never reuse
  string full_name = 3;
}
```

The `reserved` declarations are what make the removal safe. Without them, a future contributor could renumber tag 2 onto a new field of a different type — and deployed clients that still send tag 2 as a string would silently corrupt the new field. Under `WIRE`/`WIRE_JSON` the detector flags removal-without-reserve for exactly this reason; under `FILE` (forge's default, below) it flags every removal, reserved or not — see "Allowing a deliberate break".

### Worked example: renaming an RPC

```proto
// 1. Deprecate the old, add the new.
service Users {
  // Deprecated: use FetchUser. Remove after 2026-08-01.
  rpc GetUser(GetUserRequest) returns (GetUserResponse) { option deprecated = true; }
  rpc FetchUser(FetchUserRequest) returns (FetchUserResponse) {}
}

// 2. Implement FetchUser; have GetUser delegate to FetchUser server-side.
// 3. Migrate clients/codegen consumers (both methods are now available).
// 4. Once nothing calls GetUser (`forge obs removed-rpcs <env>`, below):
//    remove GetUser, GetUserRequest, GetUserResponse.
//    No `reserved` for RPC names — proto allows reuse of method names
//    once removed.
```

### Before removing an RPC: is it still called?

`buf breaking` says the contract changed; it cannot say whether anyone minds.
The env's traffic can:

```bash
forge obs removed-rpcs prod   # 0 nothing calls it, 1 still called (by whom), 2 cannot tell
```

Run it with the removal in your working tree or on your branch. It also lists
every rpc marked `option deprecated = true;` with its remaining calls, so while
one is deprecated you can watch them reach zero. Exit 2 is not a pass: some
workload that could serve the rpc has no metrics for all of the window (default
14d), or they could not be read.
A hosted env first deployed inside the window is judged from that deploy.
A caller that runs less often than the window (a quarterly job) is not seen.
Verdicts, reasons and limits: `observability/query/ops`.

### And which releases browsers still run

"After the window" means after the last tab that calls the old shape has
gone, and a browser tab keeps the JavaScript of the release it loaded for as
long as it stays open. Check before Step 3 or step 4 above:

- `forge obs skew <env> --since 24h --service <svc>` lists the releases the
  service's callers ran, with their sessions and requests. A release that
  predates the migration with sessions on it is a tab that may still call
  the old shape.
- The server spans of the deprecated rpc carry `forge.client_release`, the
  release each calling tab loaded (`services/release-handshake`). If any
  still name a release that predates the migration, those tabs call it.
- `forge.rpc.release_skew` counts calls by `same` / `skewed`; a steady
  `skewed` share long after a deploy means long-lived tabs (the default
  alert `ReleaseSkewSustained` watches it).

Then raise the service's floor to the first release that no longer calls
the old shape, in the same deploy as the removal:

```kcl
skew = forge.WorkloadSkew {min_client_release = "<first release that calls FetchUser>"}
```

Tabs older than that are refused `client_outdated` and reload onto the live
release instead of failing on a missing rpc. The deploy resolves the floor's
sequence from the env's release ledger; a floor it cannot resolve is warned
about and recorded, not enforced (`services/release-handshake`).

## Hard breaks (rare)

Deprecation isn't always possible:

- **Security.** A field leaking PII; an RPC with a fundamentally unauthenticated path that needs auth.
- **Type confusion.** A field declared `string` that should have been `bytes`; an enum value with the wrong semantics.
- **Fundamental redesign.** The old shape is no longer expressible with new requirements (e.g. a synchronous request/response API becoming event-driven).

For these, **version-rev**:

```proto
// proto/services/users/v1/users.proto
package services.users.v1;

service Users {
  // Frozen — maintenance fixes only.
  rpc GetUser(GetUserRequest) returns (GetUserResponse) {}
}

// proto/services/users/v2/users.proto
package services.users.v2;

service Users {
  rpc GetUser(GetUserRequest) returns (GetUserResponse) {}
}
```

The flow:

1. Copy the v1 proto to a v2 package. Make the breaking changes in v2.
2. Codegen emits clients for both versions.
3. Implement v2 handlers; either delegate v1 to v2 server-side (with the bug intact) or keep v1's logic frozen.
4. Migrate frontends and external callers from v1 to v2.
5. Mark the v1 service `option deprecated = true;`.
6. After the deprecation window, delete the v1 directory entirely. This DOES break v1 clients — the version rev is the advertisement that they need to migrate.

A breaking-change detector is happy with all of this because v2 is a new package; v1 is unchanged until you delete it.

## Local verification with `buf breaking`

`buf breaking` is the standard protobuf breaking-change detector. Run it against your main-branch baseline before pushing:

```bash
# Compare the working tree against the main branch on origin.
buf breaking --against '.git#branch=origin/main'

# Compare against a remote URL (matches what most CI gates do).
buf breaking --against 'https://github.com/<owner>/<repo>.git#branch=main'

# Compare against a specific commit (useful for stacked-PR debugging).
buf breaking --against '.git#ref=<sha>'
```

buf's categories, strictest first: `FILE` ⊃ `PACKAGE` ⊃ `WIRE_JSON` ⊃ `WIRE`. `FILE` (buf's default, and what the scaffolded `buf.yaml` declares) also guards generated source: deleting a field fails `FIELD_NO_DELETE` even when its number and name are reserved, and moving a message between files fails. `WIRE_JSON` guards only what deployed clients see on the wire and in JSON — so a removal is allowed once its number and name are reserved. `WIRE` additionally allows renames, so use it only if you don't ship JSON.

```yaml
# buf.yaml (as scaffolded)
version: v2
breaking:
  use:
    - FILE
```

Keep `RPC_SAME_IDEMPOTENCY_LEVEL` enabled. The scaffolded proto-breaking workflow compares against the base branch and filters only UNKNOWN-to-NO_SIDE_EFFECTS or UNKNOWN-to-IDEMPOTENT findings: older clients keep POSTing, while the server gains a guarantee. Removing or changing a shipped guarantee still fails, including RPCs such as Health that name-based lint does not classify. Other findings and tool errors also fail closed. `forge fix buf-breaking-idempotency` updates an older scaffolded workflow; customized workflows need manual integration. Direct `buf breaking` remains conservative and reports even additive declarations.

A clean exit means the change is non-breaking. A non-empty output lists each rule violation with file/line — fix or deprecate-then-rev each one.

## Rules

- **Deprecate first, remove later.** The deprecation window is typically one minor version unless the team has explicit reason to extend it.
- **Reserve removed tags AND names.** `reserved 2;` and `reserved "name";` together. Otherwise the detector correctly flags the removal as unsafe.
- **Version-rev for hard breaks.** Copy `proto/<svc>/v1/` to `v2/`, make the changes there, deprecate `v1`, delete `v1` after the window.
- **Don't loosen the breaking-change rules below `WIRE_JSON`** unless you don't ship JSON. Keep `FILE` while other code compiles against your generated stubs.

<!-- @forge-only:start -->
## Forge CI integration

Forge generates a `.github/workflows/proto-breaking.yml` workflow that runs `buf breaking` against `main` on every PR that touches `proto/**`, `buf.yaml`, or `buf.gen.yaml`. The gate is on by default.

```yaml
# .github/workflows/proto-breaking.yml (scaffolded once, then yours)
on:
  pull_request:
    branches: [main]
    paths:
      - 'proto/**'
      - 'buf.yaml'
      - 'buf.gen.yaml'

jobs:
  buf-breaking:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0
      - name: Check the base branch has protos
        id: base
        # ...writes has_protos=false, with a ::notice, when origin/<base> has
        # no .proto files yet
      - uses: bufbuild/buf-action@v1
        if: steps.base.outputs.has_protos == 'true'
        with:
          breaking: true
          breaking_against: 'https://github.com/${{ github.repository }}.git#branch=${{ github.base_ref }}'
          lint: false
          format: false
          push: false
          archive: false
          pr_comment: false
```

The workflow is generated when `forge.yaml` has `ci.lint.buf_breaking: true` (the default) AND the project has at least one service. Pushes to main itself are exempt — main is the baseline against which PRs are compared.

**The `removed-rpcs` job.** From forge v1.65.0 the workflow scaffolded for a
project with a hosted env that serves its RPCs has a second job. It runs
`forge obs removed-rpcs <env> --base origin/<base> --head HEAD` against the last
such env in promotion order, and fails when a removed rpc is still called and
when the env cannot tell. It needs the repository secret `FORGE_OBS_TOKEN`
(`deploy:read,obs:read`, the one `pgo-refresh.yml` uses); without it, on a PR
from a fork, and with a forge too old to have the command, it prints a notice
that nothing was checked and ends green.

- **Remove one anyway:** give the reason in a commit trailer on the branch,
  `git commit --allow-empty -m "chore: drop GetUser" --trailer "Override-Removed-RPCs: <reason>"`.
  The reason and who ran it are in the job summary. It covers this job only;
  buf's needs its own exemption (below).
- **A handler deleted without a proto edit** does not start this workflow, which
  triggers on `proto/**` and the buf files. Add `internal/handlers/**` to its
  `paths` to cover that.
- **An existing project** keeps the workflow it has. Copy the job from a fresh
  render: move the file away, run `forge project rescaffold
  .github/workflows/proto-breaking.yml`, and merge the two.

The buf job checks breaking changes ONLY. buf-action's defaults would also run lint and format (already gated by ci.yml's `buf lint` and pre-commit's `buf format`), push to the BSR, and post a PR comment — which fails under this workflow's read-only token ("Resource not accessible by integration"). And the PR that introduces a project's first protos passes with a notice: against a base with no protos, buf fails with `Module "path: "proto"" had no .proto files`, which is not a breaking change.

`forge.yaml` toggles whether the workflow is generated, not which rules run — edit `buf.yaml` directly to change the rule set.

## Allowing a deliberate break

The generated workflow's buf job has **no bypass marker**: it runs `buf breaking` unconditionally, and a breaking change fails the check. To land a legitimate one — internal-only protos where you control every client, the v1 deletion of the hard-break flow, or the step-3 removal under `FILE`:

**Scope the exemption in `buf.yaml`** (`ignore_only`: one rule, named files). A reserved field removal under `FILE` — exempt `FIELD_NO_DELETE` for that file, and keep the reserve rules enforcing the tombstones:

```yaml
breaking:
  use:
    - FILE
    - FIELD_NO_DELETE_UNLESS_NUMBER_RESERVED
    - FIELD_NO_DELETE_UNLESS_NAME_RESERVED
  ignore_only:
    FIELD_NO_DELETE:
      - proto/config/v1/config.proto
```

`ignore:` (every rule, for a file or directory) suits an internal-only proto consumed only by your own server. Both are permanent exemptions, reviewed in the diff, not one-time bypasses: remove the entry once the change has merged if it was a one-off.

**Merge over the red check**, if your branch protection does not require it — the failing run is then the audit trail.

**Stop gating (not recommended).** Delete `.github/workflows/proto-breaking.yml` — forge records the deletion and does not re-create it — or set `ci.lint.buf_breaking: false` before it is scaffolded. Only for protos that are an internal implementation detail with no external clients (most forge projects have one: their own frontend bundle, deployed independently).

`forge ci` does not wrap `buf breaking`; call `buf` directly (above).

## When this skill is not enough (forge sub-skills)

- **CI workflow generation and tier boundaries** — see `ci`.
- **Proto file structure, annotations, CRUD conventions** — see `proto`.
- **Splitting a service's protos into multiple files** — see `proto-split`.
- **The forge project upgrade flow** (when forge itself ships a breaking proto-shape change) — see `migration-upgrade`.
<!-- @forge-only:end -->
