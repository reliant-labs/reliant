<!--
  forge repo notes. Reliant injects forge's live framework guide
  (internal/templates/project/reliant.md.tmpl — architecture, critical rules,
  package-boundary idioms, testing basics) ahead of this file because this repo
  has a forge.yaml, so none of that belongs here. Keep this file to what is true
  of working ON forge itself.
-->

## ⛔ You are running INSIDE forge — do not kill it

The agent session reading this is itself hosted by a forge process. Commands
that stop forge, or that match processes by name, therefore terminate **your
own session** and every agent working alongside you. All in-flight work stops,
and nothing gets reported back.

Never run any of these:

- `pkill forge`, `killall forge`, `pkill -f forge`, or any pattern-matched kill
- `kill` against a PID you did not personally start

`forge env down <env>` / `--all` will not stop the process running it or any
of its ancestors — it walks its own parent chain first and reports what it
skipped — so it cannot end your session directly. It still stops every OTHER
stack it reaches, including ones other agents depend on: run `--all` only when
you mean every stack on the machine, and prefer `forge env down <env>` from
inside the project you started.

**To clean up, be surgical.** Remove only containers you created, by explicit
name (`docker rm -fv <name>` — `-v` also removes the container's anonymous
volumes; without it every image that declares a `VOLUME`, postgres included,
leaves one behind). Stop only a PID you started yourself and recorded.
Leave every pre-existing container, process and stack alone — a shared dev box
runs many of them, and another agent almost certainly depends on one.

**Leaving a stack running is the correct outcome.** It costs a little memory. A
pattern-kill costs the session, the other agents, and the work.

## Philosophy

> Forge is your LLM's best friend. It aims to scaffold a production app from day
> 0, with hooks and seams that allow the LLM to introspect, and connect your app
> to best practices like middlewares, deployments, env promotion, monitoring and
> more. It must support the happy-path 80/20 rule: 80% of users get out of the
> box happy path, but the last 20% of users are never disempowered. We provide
> escape hatches and primitives for users to build upon.

Read this before proposing a design. It rules out whole categories of answer:

- **Production from day 0, not a toy that graduates.** A scaffold that works
  only in dev, and must be replaced before shipping, has not saved anyone work
  — it has deferred it to the moment they can least afford it. What forge
  scaffolds on day 0 is the same thing that runs in prod, configured
  differently.
- **Declarative over imperative.** The state of the world is DECLARED in files
  under version control, and something converges reality to it. A setup step
  that must be _run_, in order, against a live system, is a step that can be
  skipped, half-completed, or lost when a teammate clones the repo. If a
  provisioning story requires a CLI invocation, that is a smell to be designed
  out, not documented around.
- **Primitives, not modes.** An enum of three blessed configurations is not a
  primitive; it is three products, none of which is the one a given user needs,
  and it leaves dead branches in every project that picked one. Ship the real
  thing wired up, and expose the seams that let it be rewired.
- **Working defaults, not empty ones.** A scaffolded field left blank is not
  neutral — it is a broken app plus a scavenger hunt. Scaffold values that make
  the thing RUN, and make replacing them a one-line edit in a file that already
  exists.
- **The 20% are never disempowered.** Every default is overridable, every
  generated file has an owned seam beside it, and no convenience is implemented
  as a wall.
- **Never stand in for another tool.** forge never parses, interprets or
  emulates a Dockerfile, or any other tool's input format, to do that tool's
  job: a re-implementation drifts from the real semantics and becomes a second
  builder to maintain. If docker or buildx is missing, fail with a clear error
  naming the fix.

## Package boundaries: the worked example in this repo

The framework guide's package-boundary idioms apply here first. Concretely:
`templates.Render` serves eleven unrelated template categories. It knows only
the one-method `selfDefaulting` interface, declared at the consumer — not any
payload's shape. An earlier version type-asserted one concrete struct and
reached into another domain's package, which made the shared renderer the
obvious place for every domain to special-case. See
`internal/templates/self_defaulting_test.go`, which pins the boundary rather
than the behaviour. A reach for a third interface method is the signal to ask
whether you are modelling the consumer's need or the implementation.

## Never edit CHANGELOG.md in a pull request

`CHANGELOG.md` is written **only at release time, by `scripts/release-forge.sh`**,
from the titles of the pull requests merged since the previous tag, and the same
section becomes the GitHub release notes. Nothing reads it per PR. Every PR that
appended under `[Unreleased]` conflicted with the next one at merge, so
`ci.yml`'s `checks` job fails a pull request whose diff touches it
(`scripts/check-changelog-untouched.sh`; `release/*` branches and the
`chore: release vX.Y.Z` commit are exempt).

So the PR title is the changelog entry, and it also sets the version. Write a good one, in conventional-commit form:

- `feat(scope): what a user can now do` → **Added**, and the release is a **minor**
- `fix(scope): what no longer breaks` → **Fixed**, a patch
- anything else (`refactor`, `docs`, `perf`, `chore`, …) → **Changed**, a patch
- a breaking change (`feat(scope)!: …`, or a `BREAKING CHANGE:` footer in the commit
  body) is **not allowed in v1**. The release train and `release-forge.sh` refuse to
  cut a release that contains one, and name the PR (see below). The **Breaking
  changes** section exists only for a major release, and only the owner cuts those.

A doc comment that says "record it in CHANGELOG.md" means: say it in the PR title.

## Semver at major 1: deprecate, never break

Owner decision, 2026-11-05: forge follows real semver, and its major stays at 1.
`scripts/semver-next.sh` (the same file in reliant and control-plane) computes each
release's version from the PR titles since the last final tag. Any `feat` makes
the release a minor (`v1.Y+1.0`); anything else makes it a patch. `NEXT_VERSION`
names the next minor, and the lint rollout table, codemods and playbooks are keyed
to it (`docs/releasing.md`).

A public surface never changes incompatibly within v1. The public surfaces are the
`pkg/` Go API, CLI commands, flags, exit codes and `--json` document shapes (pin bots
and consumer scripts branch on them), the `forge.yaml` and KCL schemas, the proto
options under `proto/forge`, generated-code contracts, and lint rules a consumer's
gate runs. To retire something:

- keep the old path working beside the new one;
- mark it deprecated (`// Deprecated: use X.`, `[deprecated = true]`, a hidden flag
  that warns and names the replacement), for at least 2 minors;
- leave its removal to a future major.

A major (v2) stays possible, and only the owner cuts one. forge is upgraded by
agents, so a major's contract is its upgrade path, not stability: every break it
carries ships a `migrations/<version>` playbook that `forge project upgrade list`
surfaces, with the mechanical part as a codemod (or playbook `automation:` step)
that `forge project upgrade` applies itself, and the rest written as steps an agent
can follow. The consumer-facing statement of this policy is the `migration-upgrade`
skill's "Compatibility policy"; keep the two in step.

The gates hold this line. `internal/apigate` fails an incompatible `pkg/` change
that the PR does not declare (the `api-break` label or an `API-BREAK:` line) and
ship a codemod or migration playbook for; the reviewer treats any break as a blocker;
and `scripts/semver-next.sh` refuses to cut a release over a breaking title. A new
or stricter lint rule is not a break, because it still warns before it gates
(below).

## Format with `task fmt:web`, never a bare `npx prettier`

`npx prettier` resolves whatever prettier release your machine has, not the one
the pre-commit hook pins, and a different release reformats lines you never
touched — the Checks job then fails on them. `task fmt:web` formats the files
you changed since `origin/main` (`task fmt:web -- <file>...` for named ones,
`-- --check` to report) with `scripts/prettier.sh`, which takes the version AND
the file selection from the prettier hook in `.pre-commit-config.yaml`, the one
place both are set (held equal to `templates.PrettierVersion` by
`TestPrettierVersionIsPinnedEverywhere`).

## New lint rules warn before they gate

A lint rule or lane that joins forge, or a severity raised from warning to
error, must not turn a consumer's gate red the day they pin the release that
ships it. Every rule `lint.rules` can grade has a row in
`internal/cli/lint/lint_rollout_table.go`: `IntroducedIn` is the release it
ships in (the one after `VERSION`), `GatesFrom` is the release after that. A
project whose `forge_version` is below `GatesFrom` sees the rule's findings as
warnings carrying a "new in vX; gates from vY" note, in every output mode; at
`GatesFrom` they gate. `lint.rules` still wins (`{rule: error}` opts in early,
`{rule: warn}` extends the grace period).

`TestEveryGradableRuleDeclaresItsRollout` fails a rule with no row, so a new
lane cannot land without choosing its date. Tightening an existing rule is the
same act: move its ID from `shippedRules` to `newRules` with the tightening
release. A rule that must gate on arrival is the owner's call, not yours: it
breaks every pinned consumer, so ask first. Mechanism and rules:
`internal/cli/lint/lint_rollout.go`; the consumer-facing description is in the
`ci` skill.

## A fix to a template a project owns ships a codemod

A scaffold-once file (an internal package's `observe_chain.go`, `cmd/<bin>/cmd/serve.go`)
is the project's from birth, and an edited Tier-2 starter (`Taskfile.yml`,
`.golangci.yml`) is too: changing its template reaches only projects scaffolded
after the change. So a template change existing projects need ships, in the same
PR or right after it, a template-fix codemod (`internal/codemod/templatefix.go`:
`registerTemplateFix`, keyed to `NEXT_VERSION`) that turns the old output into the
new. `forge project upgrade` applies it on the crossing, and an uncached `forge generate`
names the files still in the old shape (`Advise`). Its test renders today's
template, reverts the fix, and requires the codemod to restore the render byte for
byte, so the two cannot drift. A cosmetic change (a comment) needs none.

## Testing tiers

Run the cheapest tier that answers your question. Wall-clock budgets are
enforced conventions — if you add a test that breaks a budget, gate it. Most of
an agent's test time was measured as compile/link plus defeated caching, not
test bodies.

1. **Inner loop — every edit:** `task test:short -- ./internal/<pkg>/...`, naming only the packages you touched (`go test -short`, cached, no `-race`).
2. **Package-targeted — before committing:** `task test -- ./internal/<pkg>/...`. Full mode (no `-short`, with `-race`) for the packages you touched, so the gated slow tests run too. **`internal/cli` is the exception:** its whole full lane does not finish inside the 45m package timeout on a loaded shared host (CI splits it 4 ways, `scripts/ci-test-full-shard.sh`), so name the tests you touched: `task test -- ./internal/cli/ -run '^(TestA|TestB)$'`. Main's sharded run covers the rest.
3. **Full gate — once, at the end / main's CI:** `task test` — the whole module in main's three CI lanes from `scripts/ci-test-packages.sh` (unit and `internal/cli` under `-race -count=1`, the guards at `-p 1` without `-race`), each with its own hang budget (15m / 45m / 30m) — plus the e2e corpus: `task test:e2e` (`go test -tags e2e -count=1 -timeout 60m -run '^TestE2E' ./internal/cli/`; narrow it with `task test:e2e -- -run <regex>`). The e2e tests are `t.Parallel()` (independent projects in separate temp dirs, forge binary built once via `sync.Once`), so wall-clock is roughly the slowest fixture. Run it in the background: the full lane, `internal/cli` / `internal/tierguard` in full mode, and the e2e corpus all exceed ~2 minutes.

Rules that keep the tiers honest:

- Any test that takes **>2s** (subprocess spawns, git repos, network, real scaffolds, KCL renders, `go build`/`go list`/`go mod tidy`, `npm install`) must be skipped or have its slow side-effect bypassed under `testing.Short()` — `if testing.Short() { t.Skip("<why it is slow>; runs in task test") }` — with the slow path still exercised in full mode and CI. Never weaken an assertion — gate, don't gut. A test that is slow because its fixture waits on something it never needed to (a fake CLI that sleeps, a real `gcloud` call) is a fixture bug: fix the fixture instead of gating.
- **A test that runs under `-short` must be cache-sound.** Go's test cache keys only on what the test PROCESS opens or stats inside the module. Repo files read by a CHILD process (`go build`/`go list` over repo packages, `git` against the checkout, `kcl`/`node`/`bash` over files on disk) or by the native KCL runtime are invisible to it, so the cached run replays a stale PASS after an edit that breaks the test. Such a test either skips under `testing.Short()` or opens/stats those inputs itself (a `filepath.WalkDir` + `os.Stat` over the tree is enough — verified). Inputs that are `go:embed`ded into the test binary, or written by the test into `t.TempDir()`, are already covered.
- A package that exceeds `task test:short`'s 300s timeout has grown a slow test. Find it with `go test -short -count=1 -json ./internal/<pkg>/` and gate it; do not raise the timeout.
- e2e tests that boot servers must allocate ports with `freePortE2E(t)` (`internal/cli/scaffold_e2e_test.go`) — never hard-code a port; the corpus runs in parallel.
- e2e tests must keep all state inside their own `t.TempDir()` project; no `t.Setenv`/`t.Chdir` in parallel tests (Go panics on the combo).
- **Flaky = delete immediately; rewrite as a new deterministic test if it's worth having** (owner, 2026-11-01: "a flaky test is a broken test, and is less useful than if we just deleted that test"). The flake gate keeps a NEW flaky test out (each added or edited test runs three times). An EXISTING test that fails intermittently is deleted, not root-caused — the test, or just its flaky assertion — in the same PR that finds it, with an issue labelled `flake:removed` holding the test body and the failure signature. A failure the host causes (inotify or fd budget, disk, a registry download) makes the test `t.Skip` with a message naming the missing resource, never fail. Never re-run Actions to green: the `Flake report` workflow on main reruns a failed run's tests once and files a `flake:suspected` issue for each that then passes, without turning anything red.
- Never set a private `GOMODCACHE` either. A pull request's CI runs the `-short` tier (no `-race`); a push to main runs the full non-short suite with `-race`. So tier 2 before committing is how a gated test of yours gets exercised before it merges.

See the comment block at the top of `internal/cli/fixture_corpus_e2e_test.go` for the same tiers from the e2e corpus's point of view.

### CI: what runs where

**There is no merge queue and no pre-merge CI on GitHub** (owner, 2026-11-28: no pre-merge gate beyond the
PR check). A forge PR is landed by control-plane's **`pr` workflow** (`.reliant/workflows/pr.yaml`, design in
control-plane `docs/pr-pipeline.md`, "How a change lands"): `scripts/pr/check.sh` runs on the PR head **merged
onto current main**, the exact head is reviewed, a fixer repairs a failure (3 rounds), and on a pass the Reliant
bot squash-merges it directly. forge's `main` ruleset requires only the `Reliant review` check (plus linear history
and no force-push). Then a **push to main** runs the slow tier after the merge; a red there
opens a `main-red: forge` issue that stops the line (only a trusted fix or revert merges until it closes) and is
fixed or reverted automatically, and a release never ships a forge commit whose full tests are not green. Each
workflow's header says why its lanes are shaped the way they are; read it before moving a check between lanes.
`ci.yml`'s `CI gate` job prints every job's wall time and the critical path on each run on main: watch it when you
add a test.

**What the PR check runs for forge** (the header of control-plane's `scripts/pr/check.sh` is the list): `gofmt` and
`goimports` over the changed files; the repo-wide guard tests (`internal/removalguard`, `writeguard`, `modguard`,
`mockheaderguard`, `ciguard`, `vacuousguard`, `trimpathguard`, `pkgguard`, and the named tests in `goexec`, `templates`
and `cli`); `scripts/ci-golangci-changed.sh` over the changed packages; `forge ci verify-generated` when a generator
input changed; and `go test -short` over `scripts/ci-changed-packages.sh` (the changed packages and their importers).
The tiers below are the shape of forge's own CI as it stands in `ci.yml`; the "merge tier" is the fast tier those
jobs make up. It no longer runs on a merge group (none exists), and the pieces `check.sh` does not call (the Windows
changed-packages job, the flake gate, the KCL render tests, the license allowlists) run only where `ci.yml` still
triggers them: on `ci:run` pull requests, on push to main, and nightly.

**The rule for the fast tier: a check that cannot fit the budget is not on it** (a
five-minute median, ten at worst). A slow test skips under `-short` and runs on main; a
slow job (a linter, a scanner, another OS) runs on main. Every GitHub job is another runner to queue for
(the org runs 20 jobs at once, and was saturated half of 2026-10-21), so add a step to an existing job before adding a job.

**Pull request push** (`ci.yml`, no path filter; ~2 runner-minutes):

- **Pull request checks** (`pr-checks`) — the CHANGELOG.md guard and the pkg/ API gate
  (`internal/apigate`), the two checks that read the pull request itself (its branch name,
  labels and body). Neither can go red for anything but the pull request's own diff.
- **Review marker** — a notice. The enforcement is the required `Reliant review` check.
- `CI gate` is green as soon as those pass. It is no longer a required check (nothing queues). The reviewer reads the diff, not CI results.
- **`ci:run`** runs the whole fast tier on the pull request too, read on the next push
  (an empty commit will do; `ci.yml` does not trigger on `labeled`, because a label run
  would replace the head's `CI gate` verdict). `ci:e2e` and `ci:canary` still start their
  own workflows on `labeled`.

**The fast tier** (`ci.yml`'s `merge_group` jobs, which no longer fire; `ci:run` runs them on a pull request; 5 jobs):

- **Test** — three entries: the `-short` tier, no `-race`, as 2 package shards
  (`scripts/ci-test-shard.sh` over `scripts/ci-test-packages.sh short I N`), and the
  **flake gate**: each test the change adds or edits runs three times
  (`scripts/ci-changed-tests.sh`, `-short -count=3`; `-race` joins it on main). A test that
  fails one run in three is caught here (the `pr` check runs `go test -short` once, so write new tests deterministic). The guards' whole-repo work skips under `-short`;
  the tier runs the affordable part of it in full mode after the tests (the `pr` check runs its own list of guards, above):
  `internal/removalguard` whole (~10s), and, when the change touches Go, the module files or
  `internal/`, the named checks in `scripts/ci-guard-tests.sh` (deadcodeguard, vacuousguard,
  the GOFLAGS `-trimpath` scan, the buf template emitter guard, the skills path check; about
  a minute, `-count=1`). They were five of main's red episodes in the week to 2026-11-25.
  `internal/tierguard`'s renders and the rest run on main. `internal/ciguard` fails if the matrix misses an index. No `-count=1`: an
  unchanged package replays main's result, which works because `test-short-warm` runs the
  same command in the same environment, and `scripts/ci-normalize-mtimes.sh` stamps every
  tracked file with a content-derived mtime (Go's test cache keys files on mtime, not
  content). When the change touches the forge KCL schema module (`kcl/`), the KCL
  templates or the composition-root emitters, the same job also runs the full-mode KCL
  render tests of `internal/templates`, `internal/codegen` and `internal/cli`
  (`scripts/ci-render-tests.sh`, ~2 minutes; nothing otherwise): they skip under
  `-short`, and main went red three times on 2026-11-21/22 from a change only they could
  see. A new render test that guards those paths goes in its `tests` list.
- **Checks** — `forge ci verify-generated`, `forge ci validate-kcl`, the pre-commit hooks
  (go-vet-mod skipped), and the Go and npm dependency-license allowlists.
- **golangci-lint (changed packages)** (owner, 2026-11-08; #1947) — its own job, beside
  Test and Checks so it is never on their critical path:
  `scripts/ci-golangci-changed.sh HEAD^1`, the pinned golangci-lint (`install-release-tool`)
  over the packages the entry changed, root `.golangci.yml` and, under `pkg/`, `pkg/.golangci.yml`, reporting the
  findings in the files it changed (`--new-from-rev --whole-files`). A typical diff lints in
  well under the tier's other jobs; `internal/cli` is the slow case. Run it locally with
  `scripts/ci-golangci-changed.sh` (base: the merge base with `origin/main`; `--plan` lists
  the packages). Packages the diff did not touch stay with **Lint** on main.
- **Windows (changed packages, -short)** (`windows-changed`; owner, 2026-11-13, after four
  Windows-only reds reached main in a day): a native Windows runner runs `go test -short`
  over `scripts/ci-changed-packages.sh HEAD^1` — the packages the entry changed plus their
  direct importers, guards dropped; go.mod/go.sum runs every package. About five minutes
  for a small `pkg/` diff, 10-15 when it reaches `internal/cli` or `internal/generator`:
  the one merge-tier job over the budget, on purpose. Capped at 20 minutes. Label a pull
  request **`ci:windows`** (read on the next push) to run it before review. Main's full
  **Windows** job still runs every package.
- **Review marker** — the `Reliant review` check (`reliant-review.yml`, `scripts/ci-review-marker.sh`) requires the
  review pass marker on the pull request's current head, so a head pushed after a pass is not mergeable until reviewed.
  It is the one check the ruleset requires.
- **The same tier, locally: `task ci`.** The merge tier plus the pull request checks in
  about five minutes (`scripts/ci-premerge.sh`): the whole `-short` tier, the flake gate,
  the checks and the changed-package golangci-lint above, concurrently, one table, non-zero on any FAIL or unwaived SKIP.
  It runs the committed HEAD in the machine's fixed-path gate checkout
  (`scripts/ci-gate-checkout.sh`, under `~/.cache/forge/gate`) so unchanged packages replay
  from any worktree, and in two waves when its CPU budget is under 8 (a Reliant heavy
  command has 4); `CI_GATE_IN_PLACE=1` runs it in your checkout instead.
  `PR=<n> task ci` also reads the pull request's labels for the pkg/ API gate. It is not a
  pre-merge ritual for contributors (the `pr` workflow's check gates every PR): verify your
  change with `task test:short -- <your packages>`. `internal/ciguard` holds it to `ci.yml`.
- `ci.yml` has no path filter and a job says when it runs with one of the `if:` spellings in its header;
  `internal/ciguard` holds them, and fails a job that would run on every pull request push before review.
  (Until 2026-11-28 `CI gate` was the ruleset's required check and a merge queue ran this tier on each merge
  group, on self-hosted runners on cicd from 2026-11-26. Both are gone: no merge group fires, the runners were
  stopped, and `CI gate` is informational.)
- **Merging: open the PR non-draft when it is ready, then stop.** Open it with `gh pr create`
  (`scripts/pr-open.sh` in control-plane names your chat in the body), add no label, and report the PR URL as
  done. A draft means "not ready" and is never reviewed. The `pr` workflow reviews the exact head, runs its check,
  and posts a COMMENT review plus **`review:passed`** or **`review:changes`**; on a pass the Reliant bot
  squash-merges it directly. On `review:changes` the workflow's fixer fixes and pushes; every push is checked and
  reviewed again. `hold` keeps a PR out; `needs:human` hands it to the owner as an inbox question. While a
  `main-red: forge` issue is open only a trusted fix or revert merges (yours waits, `red:held`, and merges after).
  Never `gh pr merge` yourself, never `--admin`, never rerun Actions to see green. **Approval is a check, never a
  label** (owner, 2026-11-20): what merges is decided by the required `Reliant review` check, which reads the review
  marker on the exact head; labels are markers for people, and a granting label (`release:asap`, `merge:priority`,
  `main-red:fix`) counts only when the bot or the owner applied it.
- **Releasing: the `rc-train` workflow, never a chat.** control-plane's `rc-train` cuts a
  release candidate hourly from green mains (and holds the next cut until the previous set is promoted), or
  right after a PR labelled **`release:asap`** merges: add that label to ship sooner. It tags a commit `main`
  already has and lands the release bookkeeping (`VERSION`, `CHANGELOG.md`) as a
  `chore: release vX.Y.Z` PR; nothing pushes to `main`. Never run
  `scripts/release-forge.sh` yourself unless the owner asked you to release.
- **GitHub identity (owner, 2026-10-30): implement as the user, review and merge as the
  bot.** Commits, pushes and opening a PR are the user's (plain `git`/`gh`). Every review,
  label and merge is `reliant-labs[bot]`'s: `reliant github gh --repo
reliant-labs/forge -- <gh args>` (or `reliant github token --as app --repo
reliant-labs/forge`; reliant #1923). Never review, label or merge as `reliant-01`: its
  ruleset bypass is the owner's alone.

**Push to main** (and `workflow_dispatch` on any branch) adds:

- **Unit** — `ci.yml` Test: `go test -race -count=1` over `scripts/ci-test-packages.sh unit`
  (every package except `internal/cli` and the guards), full mode.
- **internal/cli** — `ci.yml` Test (internal/cli): the package alone, `-race -count=1`. Its
  subpackages stay in Unit.
- **Lint** — golangci-lint over the whole root and the whole of `pkg/` (under
  `pkg/.golangci.yml`), `go vet ./...`, and `go vet -tags e2e` over the e2e-tagged packages.
  The merge tier lints only the changed packages; this finds what a change broke elsewhere.
- **Test (-short whole tier, then guards)** — the merge tier's tests in one job, which saves
  the `go-build-short` and `go-mod` caches the merge-tier jobs restore
  (`.github/actions/restore-go-caches`; Checks saves `go-build-tools` on main, which
  Build and the e2e workflows restore);
  then the guards (tierguard, removalguard,
  deadcodeguard, writeguard; `-p 1`, full mode, no `-race`), whose whole-repo work the
  merge tier runs only in part (above).
- **Build (-trimpath) + go-licenses + govulncheck** — the release build flags, the second
  license opinion (Checks covers dependency licenses on a `ci:run` pull request),
  `forge ci vuln-scan --go`, the ClickHouse integration tests of `pkg/obsquery` and
  `pkg/alerting`, and every other package's integration tests (db squash, OpenBao with
  envtest, docker builds, the scaffolded MinIO and ClickStack, pgstore, blobstore,
  migratekit; `-tags=integration`, throwaway containers; under `CI` a missing docker
  fails them, `testdocker.Unavailable`, except in a Reliant gate, `RELIANT_GATE=1`,
  where they skip as `skip: docker unavailable (gate)` and the gate counts the skip). A step that narrows with `-run` must select
  every integration test of the packages it names. `internal/ciguard` fails a
  package with integration-tagged tests that no push-to-main step runs, unless
  `integrationNotInCI` says why.
- **Windows** — native: build, vet, the `-short` tier of Unit + internal/cli, and a
  scaffold+render smoke. (The merge tier does not cross-compile for Windows.)
- **e2e** — `e2e-suite.yml`: `prepare` builds the e2e test binary, forge and the codegen
  plugins once and plans 4 shards by recorded duration (`.github/e2e-timings.json`,
  `internal/e2eshard`); the shards run only `TestE2E*` tests, minus `TestE2ENightly*`; a
  coverage ledger proves they ran every selected test. **E2E Scaffold** (`e2e-scaffold.yml`)
  likewise. Label a pull request `ci:e2e` to run both on it before merging.
- **Nightly** — `nightly.yml` (schedule + dispatch): the full windows/arm64 `go vet`, the
  whole e2e suite (`select: all`, so `TestE2ENightly*` too) and E2E Scaffold. A red nightly
  on main opens, or comments on, the "Nightly CI is red" issue; the next green one closes it.

So a test gated with `if testing.Short()` runs on main, not in the PR check: mark the
slow ones, and a red main is bisected from the merge that caused it. A red main blocks
ordinary merges until the `main-red: forge` issue closes; only a trusted fix or revert
may merge while it is open. Releases remain blocked until the full suite is green.

e2e naming is load-bearing: a test in an e2e-tagged file must be named `TestE2E*` and no
untagged test may be — `internal/e2eshard`'s guard fails the test shards otherwise, because
the e2e shards select by that prefix. A test with no recorded duration is planned at the
median; `scripts/e2e-timings.sh` refreshes the file from a CI run.

A check moves off the merge tier only when it is slow AND a failure is rare and cheap to
bisect from main. Say why in its job comment.

**Fewer, larger jobs, and caches that fit.** The org runs at most 20 jobs at once across
every repository, so a job is a queue slot as well as ~45-60s of setup: checks that share
a toolchain share a job (`ci.yml`'s header lists what joined what). The repository's cache
budget is 10 GB; every scope saved on main is trimmed first to the entries that run used
(`.github/actions/trim-go-build-cache`), or the scopes outgrow the budget and evict one
another. Add a job, or a cache scope, only when sharing one is worse.

**Test-cache inputs:** `scripts/ci-go-test.sh` removes only `FORGE_SLOT_HELD` before
starting Go. A heavy-slot lease changes on every gate invocation; unsetting it in
`TestMain` is too late because Go hashes the parent's original environment. The
shards and changed-test gate share this wrapper. Repository-wide guard scans use
`internal/repowalk`: it tracks the root's entry-set changes and scanned subtrees,
not the metadata of skipped `.git`/`.forge` state. Its full-mode regression test
runs cmd/go repeatedly and proves both replay and invalidation on real input edits.

**go test's built-in vet:** on everywhere except main's full Test and Test
(internal/cli) shards, which set `GO_TEST_VET=-vet=off` for the wrapper because Lint's
`go vet ./...` vets the same packages on the same push (`TestVetOffOnlyWhereGoVetRuns`
holds the rule). The merge tier keeps it: its golangci job reports only changed files and
never vets `pkg/`. Locally `GO_TEST_VET=-vet=off task test` does the same after a
`go vet ./...` of your own. No lane adds `-ldflags=-w`: run-mode `go test` already links
with `-s -w`.

Build caches: a merge-tier job restores main's cache and never saves one; only pushes to main
save (`ci.yml`'s "Build-cache note"). A PR's cache is visible to that PR alone, and PR
saves were evicting main's entries from the repository's 10 GB budget. Main saves four
build scopes, each from one job: `short` and `tools` (what a pull request restores) on
every push, `test` and `windows` (plus e2e-prepare and the canary) once per UTC day
(`restore-go-caches`' `refresh: daily`). Every other job restores one of those. When every
job saved its own scope on every push (~9.5 GB a push), main's saves evicted the pull
request's caches and Checks ran cold (400-620s against ~185s), so a new scope needs a
reason.
