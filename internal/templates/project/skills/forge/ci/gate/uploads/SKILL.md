---
name: ci/gate/uploads
description: How `forge ci gate` uploads the test results its test rows record — the one run the gate begins (FORGE_TEST_RUN), when it uploads (tests.upload, in CI by default, --upload-tests[=required], --no-upload-tests), the --tests-event main|release|pr|local mark, the credential a gate outside Actions uses, the line and the --json tests_upload, and why it never fails the gate unless required. Use when wiring a main gate or a release lane to publish its test runs, or when a gate's runs are missing from the control plane.
---

# Test results: every gate run uploads them

The test rows record their lanes as `task test` always does (`forge test
capture`, under `.forge/tests/runs/`), into **one run the gate begins** and
exports to them as `FORGE_TEST_RUN`. After the table the gate sends that run to
the project's control plane through `forge test report --upload`'s path:
results, timings and coverage (never source), keyed by repo, commit and lane.
So a gate run on any machine — a main gate, a release lane, a laptop — feeds
the flake sweep and `forge test report --slow` with no upload step of its own.

- **When:** as `forge test report` decides, from forge.yaml's `tests.upload`:
  in CI by default, locally with `tests.upload: always` or `--upload-tests`;
  `--no-upload-tests` or `tests.upload: never` turns it off. A dirty tree is
  never uploaded.
- **What it says:** one line after the table (`forge ci gate: uploaded 2 lane
  run(s) as main: <url>`, or `forge ci gate: upload skipped: <why>`), and
  `tests_upload` in `--json` (`status`, `url`, `error`, `event`).
- **Never blocks:** an upload that cannot happen (not signed in, a control
  plane that does not store test runs) changes no exit code, unless
  `--upload-tests=required`: then the gate exits 4 when it did not happen (a
  failed check's 1 still wins). A gate whose test rows all came from the
  verdict cache recorded nothing and uploads nothing; that is not counted
  against `required`, and the empty run is removed.
- **The mark:** `--tests-event main|release|pr|local` (default: `--event`'s
  GitHub event, `push` → main, `pull_request` / `merge_group` → pr). main,
  release and pr record the runs as CI runs (not a person's local run), and
  main names the default branch when the run recorded none (a detached
  checkout), which is where the control plane scores flakes.
- **Credential:** the machine's own session (`forge login`, or a Reliant
  daemon's through `FORGE_CREDENTIAL_HELPER`), elevated for `tests:write`; or
  `FORGE_CONTROL_PLANE_TOKEN` holding `tests:write`; or, in GitHub Actions, the
  job's OIDC identity (`ci/test-report`).
- **Which rows:** every check of the `test` and `integration` lanes (an extra
  check there that runs `task test` joins too), never `flake-check`, whose
  `-count=3` lane stays its own run. `FORGE_TEST_RUN` is not part of a check's
  verdict-cache key, so a fresh run directory never misses the cache. A caller
  that already set `FORGE_TEST_RUN` (`forge test run`) keeps its run.

A script that runs the suite its own way and records runs itself uploads them
with `forge test report <run dir>... --upload --event main` (`ci/test-report`).
