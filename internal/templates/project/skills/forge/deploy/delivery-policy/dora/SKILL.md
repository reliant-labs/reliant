---
name: deploy/delivery-policy/dora
description: `delivery_policy.dora = forge.DoraPolicy {…}` — what counts as a failed change in an env's DORA figures (change failure rate, time to restore): failure signals rollback | obs_check_regressed | issue_regressed | issue_new_critical | alert:<Rule>, the failure window (default 24h, at most 168h), restore sources, and exclude_from_dora for e2e or preview envs. Blocks nothing. Recorded in the release shape; counted by the control plane once it reads it, rollback-only until then. New prod envs are scaffolded with rollback + obs_check_regressed. Also Workload.test_lanes and the PR numbers a release records.
---

# What counts as a failed change (DORA)

**Recorded, not counted yet.** forge validates `dora` and records it in the
release shape (`delivery_policy.dora`, the bundle feature `shape-dora-policy`).
The control plane's delivery figures (`GetDoraMetrics`, the `delivery`
dashboard panel, the console's Releases page) count by it once the control
plane reads it; until then every env is counted by the default below, and a
control plane that predates the field is sent the policy without it. It
**blocks nothing**: it says how promotions are counted, never whether one may
ship, so it is never refused to an older control plane.

```kcl
delivery_policy = forge.DeliveryPolicy {
    dora = forge.DoraPolicy {
        count_as_failure = ["rollback", "obs_check_regressed", "alert:CheckoutErrors"]
        failure_window   = "48h"
    }
}
```

A deployment is a **failed change** when a signal it names follows it within
`failure_window`:

| Signal | Means |
|---|---|
| `rollback` | a promotion back to a release the env ran before (today's only signal) |
| `obs_check_regressed` | the release's verdict is FAIL (`forge obs check`, `observability/check`) |
| `issue_regressed` | the release regressed a resolved issue (`forge obs issues`) |
| `issue_new_critical` | a new critical issue first seen in the release |
| `alert:<RuleName>` | the env's alert rule of that name fired (`observability/alerts`) |

| Field | Default | Rule |
|---|---|---|
| `count_as_failure` | `["rollback"]` | at least one; each a signal above, once |
| `failure_window` | `"24h"` | a Go duration of whole `h`/`m`/`s`, more than 0, at most `168h` |
| `restore_sources` | `["release_ledger", "alert:DeployFailed"]` | where time to restore is measured from: `release_ledger` (a failed change until the promotion that replaced it) and `alert:<RuleName>` (firing until resolved) |
| `exclude_from_dora` | `False` | `True` keeps the env out of blended figures (an e2e or preview env) |

**Unset is today's definition**: a rollback within 24h, restored by the
replacing promotion or the `DeployFailed` alert. `dora = forge.DoraPolicy {}`
is the same and records nothing, so it hashes as an env that declares none.

**Scaffolded prod.** `forge project new` writes a
prod env counting a rollback **or** a release `forge obs check` judges FAIL:
`count_as_failure = ["rollback", "obs_check_regressed"]`. Existing envs are not
changed; add the line to count regressions too.

The definition is per env, never per project: prod's bar differs from dev's,
and blended figures across envs with different definitions are labelled as
such by the reader. Go: `release.ShapeDoraPolicy`,
`release.ShapeDeliveryPolicy.DoraResolved()` (the policy in force, the default
for none).

## Test lanes on a workload

A test lane names the runs that cover a workload's code, so its runs, flakes
and coverage read against the workload (`ci/test-report`):

```kcl
api = fw.Workload {
    name = "api"
    test_lanes = [forge.TestLane {name = "unit", required = True}, forge.TestLane {name = "integration"}]
}
```

`name` is the lane its runs are captured under (`forge test capture --lane`:
letters, digits, `-`, `_`). `required = True` says a release of the workload
should carry a passing run of it; it is recorded for the control plane to flag
a release without one and **refuses no promotion** (gate one with
`required_gates`). Recorded as `shape.workloads[].test_lanes` (bundle feature
`shape-workload-test-lanes`), stripped for a control plane that predates it.

## The pull requests a release contains

At `forge env build --release`, the commit range a release records over the
one it was cut after (`deploy/release`) also records the PR numbers its commit
subjects name, as GitHub writes them: a squash merge's trailing `(#123)` and a
merge commit's `Merge pull request #123 from …` (`commits.pull_requests`, read
from git alone: no network call). A shallow CI clone records only the PRs of
the commits it had (`truncated`). It is what lead time from PR to production
will be measured from.
