---
name: readiness/checks/code
description: Readiness checks for change management, linting and testing. Reviews and required checks, lint coverage, formatting, types, custom rules, local hooks that really fail, end-to-end tests, coverage reporting, flaky-test tracking and performance checks, each with why it matters, how to check it in several languages and the usual fix.
emit: both
applies: any
---

# Readiness checks: change management, linting, testing

`readiness/checks` has the results, the CI commands and the traps that apply to
every area. Read it first.

## Change management

| Check | Why it matters | How to check | Usual fix |
|---|---|---|---|
| **A second person reviews changes (key)** | One person's mistake reaches users unseen | Count human approvals on the last 40 changes merged to the main branch. Leave bots out, and say which branch the count covers | Require one approval in the Git host's settings |
| **Checks run on every change** | A problem is cheapest to fix before it merges | Compare the last 40 merged changes with their CI runs. Look for paths or branches that skip CI | Run CI on every pull or merge request |
| **Checks must pass before merging (key)** | A check nobody has to pass gets ignored | Compare the checks that run with the list of required ones | Mark them as required in the Git host's settings |

**Good:** every change is checked, the checks that matter can block it, and
someone else reads it.

**Trap:** on a team of one, a second reviewer **does not apply**, and the area
can still be scored on the other two checks. An automated review is useful, but
it isn't a second person. You may not be able to see every merge rule, so ask
before you call required checks a Gap.

## Linting

| Check | Why it matters | How to check | Usual fix |
|---|---|---|---|
| **A linter covers the code (key)** | It catches common bugs without anyone looking | Find the config for each language. List the folders and rules it leaves out | Turn on the standard rules for each language |
| **Lint runs in CI and can block (key)** | A linter that only runs on laptops gets skipped | Find the CI step. Does a finding fail the job? | Add the lint command to CI, and let a finding fail it |
| **Formatting is automatic** | Reviews stay about behaviour, not spaces | Look for a formatter, and a CI step that checks it | Run the formatter in check mode in CI |
| **Types are checked** | Wrong data is caught before users meet it | Is the type checker run in CI? How strict is it, and what's ignored? | Check types in CI, strict for new code first |
| **Custom rules for the team's own conventions** | The same review comment stops coming back | Look for the team's own lint rules, or tests that check the code's structure | Turn a repeated review comment into a rule |
| **Local checks really stop a bad change** | People trust a hook that may do nothing | Read the hook and the script it calls. Does a finding return an error? Who has it installed? | Make the script fail, and run the same one in CI |

| Language | Linter | Formatter | Types |
|---|---|---|---|
| JavaScript, TypeScript | ESLint, Biome | Prettier, Biome | `tsc --noEmit` with `strict` |
| Python | Ruff, Flake8, Pylint | Ruff, Black | mypy, Pyright |
| Go | golangci-lint, `go vet` | gofmt | the compiler |
| Java, Kotlin | Error Prone, SpotBugs, detekt | Spotless, ktlint | the compiler |
| C# | the built-in analyzers | `dotnet format` | the compiler, with nullable checks on |
| Ruby | RuboCop | RuboCop | Sorbet, RBS |
| Rust | Clippy | rustfmt | the compiler |
| PHP | PHP_CodeSniffer | PHP CS Fixer | PHPStan, Psalm |

These tools are free. If one is installed but unused, the fix is to turn it on.

```bash
# switched-off rules: how many, and where
rg -c 'eslint-disable|@ts-ignore|# noqa|# type: ignore|//nolint|rubocop:disable|@SuppressWarnings' .
# hooks, and lint steps that can't fail
ls .pre-commit-config.yaml .husky lefthook.yml .githooks 2>/dev/null
rg -n --hidden '\|\| true|--exit-zero|continue-on-error|allow_failure' -g '!.git' -g '!node_modules' .
```

**Good:** each language is covered, the same command runs on laptops and in CI,
and a finding blocks the merge.

**Trap:** a config file proves nothing until you see the command run. Check what
it leaves out: a linter can pass because it skips most of the code. Generated
code is fine to skip. Custom rules may be ordinary tests, so search the tests
before you call them a Gap. For a compiled language, types are In place if every
change is built in CI.

## Testing

| Check | Why it matters | How to check | Usual fix |
|---|---|---|---|
| **Tests run on every change (key)** | Broken code is caught before it merges | Find the CI step, and count the tests that ran in a recent log | Run the test command on every change |
| **The main branch stays green** | On a red branch, nobody notices a new failure | Read the last 100 runs. How many failed, and for how long? | Fix or undo a red change the same day |
| **Supported versions and platforms are tested** | Users run what you say you support | Compare what the docs and package files promise with what CI runs. Only building or importing on a promised platform is Partly | Test the oldest and newest supported version |
| **End-to-end tests run in CI (key)** | Parts can pass alone and fail together | Find tests that use the product as a user does: sign up, pay, do the main task. Did they run or skip? | Start with one test of the main user path |
| **Coverage is reported** | It shows which code no test reaches | Is coverage measured in CI, and does anyone see it on a change? | Publish the report the test tool already makes |
| **Flaky tests are tracked** | People learn to ignore a test that fails at random | Look for automatic retries, re-runs, and a list of known flaky tests with owners | List them, give each an owner, then fix or remove it |
| **Performance is checked for regressions** | Slow creeps in one change at a time | Look for benchmarks, load tests or size limits in CI, compared with an earlier result | Track one number for the slowest important path |

| Language | Coverage | Retries that hide flaky tests | Speed |
|---|---|---|---|
| JavaScript, TypeScript | Vitest or Jest `--coverage` | `retries`, `jest.retryTimes` | Lighthouse CI, size limits |
| Python | coverage.py, pytest-cov | pytest-rerunfailures, `--reruns` | pytest-benchmark |
| Go | `go test -coverprofile` | wrappers that run a failed test again | `go test -bench`, benchstat |
| Java, Kotlin | JaCoCo | Gradle or Maven retry settings | JMH |
| C# | Coverlet | test retry attributes | BenchmarkDotNet |
| Ruby | SimpleCov | rspec-retry | benchmark-ips |

Playwright, Cypress and Selenium drive a browser from most languages. k6 and
Locust put load on any web service. Never run a load test during a review.

```bash
# skipped tests, and tests that run only when a variable is set
rg -n '\.skip\(|\.only\(|\bxit\(|pytest\.mark\.skip|t\.Skip(f|Now)?\(|@Disabled|@Ignore' .
rg -n 'process\.env\.|os\.environ|os\.Getenv\(' -g '*test*' -g '*spec*' -g '**/tests/**' -g '**/e2e/**' .
git log --since='3 months ago' --oneline -i --grep='skip ci' --grep='ci skip' origin/main
```

In a Go repo, `go test -json ./... | forge ci verify-test-run` lists packages
that skipped so many tests that their pass proves little. It needs no forge
project, but the tests need approval first.

**Good:** the main user paths are tested on every change, against the same kind
of database as production, and a red main branch is fixed the same day.

**Trap:** a test suite can be large and never touch sign-up or payment. Open the
log before you report a failed job. No coverage target isn't poor coverage: this
check asks only whether anyone can see the number.
