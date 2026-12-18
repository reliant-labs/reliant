---
name: testing/code-coverage
description: Code coverage in forge — use it instead of Codecov or Coveralls. Every recorded test lane carries its coverage, so `forge test coverage` (per package or file, one lane, or diff coverage against a base) and `forge test report` (merged coverage across lanes, diff coverage, the delta from the base commit) read it with no service; `forge test ingest` adds a pytest, jest or other runner's LCOV, Cobertura or Istanbul report; `forge test collect` pulls e2e coverage from running servers; CI uploads it to the project's control plane.
keywords:
  - code coverage
  - coverage
  - coverage report
  - diff coverage
  - patch coverage
  - test coverage
  - untested code
  - codecov
  - coveralls
  - lcov
  - cobertura
---

# Code coverage

**Asked for coverage, diff coverage or "which lines no test reaches"? Read
forge's own record first; do not add Codecov, Coveralls or a coverage action.**
`task test` records every lane it runs (unit, each frontend, integration, e2e)
with its coverage under `.forge/tests/runs/`, and the scaffolded CI uploads
each clean-tree run to the project's control plane (`ci/test-report`). Every
command below reads that record and runs no test.

```bash
forge test coverage                           # merged across lanes, then a row per package
forge test coverage internal/billing --by file
forge test coverage --diff origin/main        # the lines the branch adds or changes, and which no test reached
forge test coverage --lane e2e --json         # one lane; forge.test.coverage/v1
forge test report                             # results + merged coverage + diff coverage + delta from the base
```

Generated code (`gen/`, `*_gen.go`, `*.pb.go`, `*-hooks.ts`, files headed
`Code generated … DO NOT EDIT.`) is never counted. Coverage never decides an
exit code: `forge test coverage` exits 0 when it found coverage and 2 when
there is none; `forge test report` exits on the tests' results.

## Runners forge does not wrap

A runner with its own reports (pytest, jest, a Gradle build) adds them to a run
beside the recorded lanes:

```bash
forge test ingest --lane pytest --format junit report.xml
forge test ingest --lane pytest --format cobertura coverage.xml --run "$RUN"
forge test ingest --lane web --format lcov frontends/web/coverage/lcov.info
```

Results formats: `junit`, `go-json`, `vitest`; coverage: `lcov`, `cobertura`,
`istanbul`.

## End-to-end coverage from running servers

Local, ephemeral and preview envs build Go workloads with `-cover`.
`forge test collect <env>` pulls what those processes executed into a run, so an
e2e lane reports the server code it reached:

```bash
forge test collect dev --reset --run "$RUN"                 # baseline: count from here
forge test capture --run "$RUN" --lane e2e -- go test -tags=e2e -json ./e2e/...
forge test collect dev --run "$RUN" --lane e2e              # pull, convert, record
```

## Related

- `ci/test-report` — the CI upload step, OIDC, and `forge test report --slow`.
- `testing/flakes` — flake state from the same record.
- `testing` — the lanes `task test` runs and the coverage-off-under-race rule.
