---
name: testing/flakes
description: Flaky tests in forge — use it instead of a flaky-test service (BuildPulse, Trunk). `forge test flakes` computes each test's flake state (suspected, flaky, quarantined, fixed) from the recorded runs and files or closes one issue per flake (`--issues`); `forge test flakes confirm` reruns a red run's failures once to tell a flake from a break; `forge test flakes gate` runs every test a change adds or edits three times; `forge test quarantine` parks one while it is fixed; `forge test report --slow` ranks flake state over a window.
keywords:
  - flaky tests
  - flaky test
  - flaky
  - test flakes
  - flake rate
  - intermittent test failures
  - nondeterministic tests
  - buildpulse
---

# Flaky tests

**Asked which tests are flaky, or whether a red run is a flake? Read forge's own
test record; do not add a flaky-test service.** Every lane `task test` records
(`.forge/tests/runs/`) is evidence, and the commands below judge it.

```bash
forge test flakes                              # every test's flake state, with the quarantine command for each
forge test flakes --state suspected --json     # forge.test.flakes/v1
forge test flakes --issues --dry-run           # one flake:suspected issue per flake (gh), closed when it leaves
forge test flakes confirm --run <gh run id>    # rerun a red run's failing tests once, alone: flake or break?
forge test flakes gate --base origin/main      # run each test the branch adds or edits 3 times
forge test report --slow --since 30d           # slowest tests over a window, each with its flake state
```

States: **suspected** (one confirmed event: a failure the same tree also
passed), **flaky** (events on two or more commits in 30 days), **quarantined**
(an entry under `ci/quarantine/`), **removed**, **fixed**. Failures that match a
host signature (network, disk, ports, docker, timeouts under load) never score:
they are reported as host health. `confirm` classifies each failure as
confirmed, real, raced, host, correlated, inconclusive or unattributed, and
always exits 0.

## Then: delete, fix or quarantine

A flake is deleted or made deterministic. While that happens,
`forge test quarantine add <Test> --owner <who> --issue <url>` keeps the test
running and recorded but forgives its failure; the entry expires in 48 hours.
Detail: `ci/gate/quarantine`. The gate's opt-in `flake-check` row runs
`flakes gate` on every branch (`ci/gate`, "The flake gate").

To retry only exact, unchanged failures once in a merge tier, with evidence a
reviewer can verify, use `forge ci retry-failed` (`ci/retry-failed`), never a
blanket rerun.

## Related

- `testing/code-coverage` — coverage from the same record.
- `ci/test-report` — uploading runs to the control plane.
- `testing/test-waits` — the waits that make tests flaky, and their lint.
