---
name: ci/test-report
description: The Report test results step in the scaffolded ci.yml — uploading each test lane and its coverage to the project's control plane, GitHub OIDC (id-token: write, no secret, the Reliant GitHub App linked to the org), the FORGE_CONTROL_PLANE_TOKEN secret that overrides it, fork pull requests, and why the step never fails the job; uploading from a gate outside Actions (`forge test report --upload --event main|release|pr`), ranking slow and flaky tests (`forge test report --slow --since 30d`), and where CI time goes, the costly lanes and tests that caught nothing (`forge test report --cost`).
keywords:
  - test results
  - test analytics
  - test history
  - slowest tests
  - test trends
---

# Report test results

`task test` and `task test:integration` record every lane they run, with its
coverage, under `.forge/tests/runs/` (gitignored). The scaffolded `ci.yml`'s
`test` and `integration-test` jobs each end with a step that sends that record
to the project's control plane:

```yaml
test:
  permissions:
    contents: read
    id-token: write
  steps:
    # ...
    - name: Report test results
      if: ${{ !cancelled() }}
      run: task test:report -- --upload || echo "forge test report exited $? (the test step above is the verdict)"
```

Tie a lane to the workload whose code it tests with `Workload.test_lanes`
(`forge.TestLane {name = "unit", required = True}`): recorded in the release
shape so its runs read against that workload; it refuses no promotion
(`deploy/delivery-policy/dora`).

## No secret: GitHub OIDC

The step needs no secret. The job's `id-token: write` lets GitHub mint an OIDC
token for the run, and forge exchanges it with the control plane for a
`tests:write` token that lasts minutes. A job-level `permissions` block replaces
the workflow's, so it repeats `contents: read`; no other job gets `id-token`.

The control plane accepts the exchange only for a repository it can tie to your
org: the Reliant GitHub App must be installed on the repository's GitHub owner,
with the repository selected, and an org admin must link that installation to
the org in the web app's organization settings (Reliant cloud:
https://app.reliantlabs.io). Until then the exchange is refused with the
remedy in its message, and the step prints it on one line and stays green.

A fork's pull request gets no OIDC token, so it skips the upload green. One
exception: a private repository with "Send write tokens to workflows from fork
pull requests" enabled gives fork PRs a token, so their runs are recorded under
`refs/pull/N/merge`. That is accepted; the org can turn the setting off.

A workflow forge scaffolded before v1.12.0 gets the permission with `forge fix
ci-oidc-permissions` (`forge skill load migrations/v1.12.0/ci-oidc-uploads`).

## Or a secret

To upload with a token instead (CI that is not GitHub Actions, or an org that
has not linked the App), store a token with the `tests:write` scope as a
secret and pass it to the step:

```yaml
      env:
        FORGE_CONTROL_PLANE_TOKEN: ${{ secrets.FORGE_CONTROL_PLANE_TOKEN }}
```

The secret, if set, overrides OIDC. A `deploy:write` token also works, so a CI
that already deploys needs no new one. A person signed in to the web app mints
it under Settings → API tokens (Reliant cloud:
https://app.reliantlabs.io/settings/tokens), then stores it:

```bash
gh secret set FORGE_CONTROL_PLANE_TOKEN
```

With no credential at all the step prints one line (`upload skipped: …`) and
the job stays green. In GitHub Actions the same reason is also a warning on the
run's summary, titled `Test results not uploaded` (`Test results only partly
uploaded` when some parts were left out), whenever an upload that was asked for
(`--upload`, or the CI default) is skipped or fails. The step never decides the
job's result: the test step above it is the verdict.

## From a gate outside Actions

`forge ci gate` uploads the runs its test rows recorded itself, in CI by
default and anywhere with `--upload-tests` (`ci/gate`, "Test results"). A
script that runs the suite its own way (a main gate, a release lane) uploads
the runs it recorded with:

```bash
forge test report <run dir>... --upload --event main     # or release, pr
```

`--event` marks the runs: main, release and pr record them as CI runs rather
than a person's local runs, and main names the default branch when the run
recorded none (a gate on a detached checkout); local records them as local.
The mark is the report's `upload.event` and is named on the upload's line. The
credential is the machine's session (`forge login`, or a Reliant daemon's
through `FORGE_CREDENTIAL_HELPER`), which forge elevates for `tests:write`, or
`FORGE_CONTROL_PLANE_TOKEN`. `--upload=required` exits 4 when the upload did not
happen; without it a failed upload is one line and changes nothing.

## Slow and flaky tests: `--slow`

```bash
forge test report --slow                       # the 20 slowest, last 30 days
forge test report --slow --since 7d --lane unit --top 10 --json
```

ranks the slowest top-level tests over the window: runs seen, median, p90 and
longest time, failures in the window and flake state (healthy, suspected,
flaky, quarantined, fixed, removed). It reads the project's control plane when
the machine is signed in and it records test runs, else the local record;
`--source local|control-plane` picks one and the `forge.test.slow/v1`
document's `source` says which answered. The control plane is read in bounded
steps (at most 200 lane runs, each run's 20 slowest tests as candidates, the
50 slowest measured over their newest 50 runs); the document's `bounds` say
so, and a test measured over fewer runs than it had is `sampled`.

## Where CI time goes: `--cost`

```bash
forge test report --cost                       # lanes and tests, last 30 days
forge test report --cost --since 7d --event main --json
```

ranks the lanes by what they cost a day (CPU time when every lane run in the
window recorded it, else wall time: the `forge.test.cost/v1` document's
`cost_basis`, never the two mixed), then the top-level tests by their time a
day, then the "expensive, never caught anything" candidates: the most costly
rows that together make 80% of the cost and failed neither outside a pull
request (a failure only ever classified a flake does not count) nor in a pull
request check. Each candidate's `hint` says what to do: review a lane or move
it to a nightly lane; delete a test or quarantine it
(`forge test quarantine add <id> --reason …`). A control plane that serves the
cost read answers in one call; one that records test runs without it is read
in `--slow`'s bounded steps (`composed` and `bounds` in the document), and the
local record reads every run in the window. The `notes` say what each number
means where it was read.

## Turning it off

- `FORGE_TESTS=off` records nothing for one run.
- `tests.upload: never` in `forge.yaml` turns upload off for the project.
- `FORGE_CI_OIDC=off` on the step stops forge asking GitHub for a token.

Locally, `task test:report` summarises the last recorded run; add `--upload` to
send it from your machine once you are signed in. A project scaffolded before
v1.12.0 gets the capture with `forge project upgrade`.
