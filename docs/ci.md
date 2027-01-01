# Testing and CI for forge itself

This is the detail behind the short "Testing tiers" and "CI" sections of the repo-root
`reliant.md` (which every agent session loads). Read it before adding a slow test, moving a
check between lanes, or touching `.github/workflows/`, `scripts/ci-*.sh` or a guard package.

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
- Never set a private `GOMODCACHE` either. A pull request's check runs the `-short` tier (no `-race`); main's gate runs the full non-short suite with `-race` after the merge. So tier 2 before committing is how a gated test of yours gets exercised before it merges.

See the comment block at the top of `internal/cli/fixture_corpus_e2e_test.go` for the same tiers from the e2e corpus's point of view.

## CI: what runs where

**There is no merge queue and no pre-merge CI on GitHub** (owner, 2026-11-28: no pre-merge gate beyond the
PR check). A forge PR is landed by control-plane's **`pr` workflow** (`.reliant/workflows/pr.yaml`, design in
control-plane `docs/pr-pipeline.md`, "How a change lands"): `scripts/pr/check.sh` runs on the PR head **merged
onto current main**, the exact head is reviewed, a fixer repairs a failure (3 rounds), and on a pass the Reliant
bot squash-merges it directly. forge's `main` ruleset requires only the `Reliant review` check (plus linear history
and no force-push).

**Main is judged on our own runners, not on GitHub Actions** (2026-12-02). Every push to main runs control-plane's
**`main-gate` workflow** (`.reliant/workflows/main-gate.yaml`, `scripts/main-gate/main-gate.sh run forge`), which runs
forge's `task gate` (`scripts/gate.sh test`: the unit, cli, guards, e2e and integration lanes), `task gate:lint` and
`task gate:build` at the pushed commit, coalescing a burst to the newest push. Its verdict is a git note on
`refs/notes/ci-full` of github.com/reliant-labs/forge (`ci-full-note/v1`: `sha`, `result` `pass`/`fail`, the steps
and their failures; read one with `git fetch origin refs/notes/ci-full:refs/notes/ci-full && git notes
--ref=refs/notes/ci-full show <sha>`). A host that could not judge publishes no note. A failing note opens a
`main-red: forge` issue that stops the line (only a trusted fix or revert merges until it closes) and is fixed or
reverted automatically; a release needs a passing note on the exact commit (`scripts/check-release-tests.sh`).
On GitHub Actions a push to main runs **only `ci.yml`'s `windows` job** (no runner of ours runs Windows); the rest of
the old push-to-main tier below, `CI gate` included, runs on Actions only by `workflow_dispatch`. Each workflow's
header says why its lanes are shaped the way they are; read it before moving a check between lanes.

**What the PR check runs for forge** (the header of control-plane's `scripts/pr/check.sh` is the list): `gofmt` and
`goimports` over the changed files; the repo-wide guard tests (`internal/removalguard`, `writeguard`, `modguard`,
`mockheaderguard`, `ciguard`, `vacuousguard`, `trimpathguard`, `pkgguard`, and the named tests in `goexec`, `templates`
and `cli`); `scripts/ci-golangci-changed.sh` over the changed packages; `forge ci verify-generated` when a generator
input changed; and `go test -short` over `scripts/ci-changed-packages.sh` (the changed packages and their importers).
On any Go change it also runs the walking tests of `scripts/ci-test-packages.sh walkers` (`guards-walkers`): the
packages whose tests walk the module's Go files, found from their sources rather than listed, because the package a
change breaks such a guard from neither is nor imports it. A test that walks a tree of its own (a fixture, a rendered
project) opts out with `ci-test-packages:not-a-tree-walker` in a comment.
The tiers below are the shape of forge's own CI as it stands in `ci.yml`; the "merge tier" is the fast tier those
jobs make up. It no longer runs on a merge group (none exists), and the pieces `check.sh` does not call (the Windows
changed-packages job, the flake gate, the KCL render tests, the license allowlists) run only where `ci.yml` still
triggers them: on `ci:run` pull requests, on `workflow_dispatch`, and nightly.

**The rule for the fast tier: a check that cannot fit the budget is not on it** (a
five-minute median, ten at worst). A slow test skips under `-short` and runs on main; a
slow job (a linter, a scanner, another OS) runs on main. Every GitHub job is another runner to queue for
(the org runs 20 jobs at once, and was saturated half of 2026-10-21), so add a step to an existing job before adding a job.

**Pull request push** (`ci.yml`, no path filter; ~2 runner-minutes):

- **Pull request checks** (`pr-checks`) — the CHANGELOG.md guard, the committed-binary guard
  and the proto compatibility check (`scripts/check-compat.sh proto`), the checks that read the
  pull request itself (its branch name, commits and labels). None can go red for anything but
  the pull request's own diff.
- **Review marker** — a notice. The enforcement is the required `Reliant review` check.
- `CI gate` is green as soon as those pass. It is no longer a required check (nothing queues). The reviewer reads the diff, not CI results.
- **`ci:run`** runs the whole fast tier on the pull request too, read on the next push
  (an empty commit will do; `ci.yml` does not trigger on `labeled`, because a label run
  would replace the head's `CI gate` verdict). `ci:e2e` still starts its own workflow on
  `labeled`.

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
  over the packages the entry changed, root `.golangci.yml` and, under `pkg/`, `pkg/.golangci.yml`, then again under
  `--build-tags` for each changed directory holding build-tagged files (`scripts/golangci-tag-passes.sh`: e2e,
  integration; a directory with both, `internal/cli`, once under all of them when each set type-checks alone and its
  dependencies are the same source),
  reporting the findings in the files it changed (`--new-from-rev --whole-files`). A typical diff lints in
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
  It is not a pre-merge ritual for contributors (the `pr` workflow's check gates every PR): verify your
  change with `task test:short -- <your packages>`. `internal/ciguard` holds it to `ci.yml`.
- **The full Linux suite: `task gate`, `task gate:lint`, `task gate:build`** (`scripts/gate.sh`): the unit and
  `internal/cli` lanes under `-race` in `ci.yml`'s shards, each a lane of its own (`unit-1`, `unit-2`, `cli-1`..`cli-4`,
  through `scripts/ci-test-full-shard.sh`), the guards, the e2e corpus but `TestE2ENightly*`, then main's Lint job exactly
  (golangci-lint over the root and `pkg/`, untagged and then once per build-tag set `scripts/golangci-tag-passes.sh`
  lists, `go vet`, `go vet -tags e2e`), `forge lint` over forge itself
  (`GATE_FORGE_LINT=0` skips it; that lane alone, which every contributor runs before a PR, is `task lint:forge`:
  `scripts/forge-lint.sh`, which provisions the pinned golangci-lint itself and passes `-- <lint args>` through), and
  the release build. What forge main's gate (control-plane's `main-gate` workflow, on our own runners) runs on every
  push to main. Before a lane, `scripts/gate-tools.sh` provisions what the lanes need at forge's own pins into
  `.forge/tools/bin` (`GATE_TOOLS_BIN`), first on PATH: kcl, pre-commit, golangci-lint, buf, task, dlv and migrate
  through `scripts/ci-tools.sh`'s machine-wide cache, forge built from the checkout and its codegen tools. The host's
  own tools (node, pnpm, docker, k3d, kubectl, helm) are checked up front; a missing one, or a failed provisioning,
  exits 2 (UNPROVEN), never 1, as does a `kernel.yama.ptrace_scope` other than 0 when the e2e lane runs. Each lane
  sees the tools of the Actions job it stands for and no more (the unit, cli and guards lanes: buf, migrate, task; a
  test that needs another tool skips there, as on Actions), runs with `CI=true`, and the shards' hang detector is 60m
  per test binary, twice CI's, for a shared host. `internal/ciguard` holds the tool lists to e2e-suite.yml's and
  ci.yml's and the pins to the workflows'. The integration lanes start once e2e has finished, and every lane runs at a
  GOMAXPROCS sized to the threads the gate's cgroup may still fork (`GATE_THREADS` overrides it): twelve lanes at Go's
  defaults ran the main gate's 4096-thread command cgroup out and failed every fork with EAGAIN (control-plane#4765).
  `scripts/gate.sh`'s header, "THE THREAD BUDGET", has the model. Every lane is recorded as a lane of a `forge test`
  run under the invocation's log directory, `runs/<lane>` in the test stage and one `runs/lint` in the lint stage,
  for the main gate to upload. The e2e and guards lanes are recorded with their test results (each test's elapsed
  time), as the shards are; each shard records its work before its tests' clock (the package listing, internal/cli's
  `-list` build) as lane `compile`; a lane with no test results (coverage, the lint stage's) is
  `forge test capture --format none` (its duration, CPU and exit status). The header's "THE RECORD" has the layout.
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

**The slow tier** (on our runners by control-plane's `main-gate` for every push to main; on Actions by
`workflow_dispatch` on any branch, except **Windows**, which Actions runs on every push to main):

- **Unit** — `ci.yml` Test: `go test -race -count=1` over `scripts/ci-test-packages.sh unit`
  (every package except `internal/cli` and the guards), full mode.
- **internal/cli** — `ci.yml` Test (internal/cli): the package alone, `-race -count=1`. Its
  subpackages stay in Unit.
- **Lint** — golangci-lint over the whole root and the whole of `pkg/` (under
  `pkg/.golangci.yml`), then over the build-tagged packages under their tags (one pass per tag set
  `scripts/golangci-tag-passes.sh` lists: `e2e,ml_serving_e2e`, `integration`), `go vet ./...`, and
  `go vet -tags e2e` over the e2e-tagged packages.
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
  package with integration-tagged tests that no slow-tier step runs, unless
  `integrationNotInCI` says why.
- **Windows** — native: build, vet, the `-short` tier of Unit + internal/cli, and a
  scaffold+render smoke. (The merge tier does not cross-compile for Windows.)
- **e2e** — `e2e-suite.yml`: `prepare` builds the e2e test binary, forge and the codegen
  plugins once and plans 4 shards by recorded duration (`.github/e2e-timings.json`,
  `internal/e2eshard`); the shards run only `TestE2E*` tests, minus `TestE2ENightly*`; a
  coverage ledger proves they ran every selected test. **E2E Scaffold** (`e2e-scaffold.yml`)
  likewise. On Actions both run nightly, by dispatch, and on a pull request labelled `ci:e2e`;
  main's gate runs the e2e lane (no `TestE2ENightly*`) for every push; E2E Scaffold, which no
  main-gate red in 30 days was, runs only nightly.
- **Nightly** — `nightly.yml` (schedule + dispatch): the full windows/arm64 `go vet`, the
  whole e2e suite (`select: all`, so `TestE2ENightly*` too), E2E Scaffold, and web-runtime's
  browser smoke test (`npm run test:browser`, real Chromium).
- **Red schedules** — `scheduled-red.yml` (twice a day): every workflow here with a `schedule:`
  whose newest scheduled run is red has one open issue, "Scheduled run is red: <workflow>",
  labelled `ci:scheduled-red`; the schedule's next green run closes it. A new scheduled
  workflow is covered with nothing to add (`scripts/scheduled-red.sh`). It also judges `ci.yml`'s
  pushes to main, the Windows job, which the main gate does not read: two red ones in a row have
  an issue "Pushes to main are red: CI" with the same label, closed once a push is green. It
  holds no merge and no release.
  The same job fails, and so gets an issue, when a `uses:` in `.github` names an action, tag or
  commit that does not exist upstream (`scripts/action-refs.sh`).
- **Expo versions** — `expo-versions.yml` (daily): one `deps:expo-outdated` issue while Expo
  recommends newer versions than the mobile scaffold pins. The gate asks Expo nothing: a check
  that compares with what a service publishes today belongs in a scheduled job, not in a test.
- **Mobile device** — `mobile-device.yml`: native sign-in on a real iOS simulator
  (`macos-latest`; nightly and dispatch only, never on a pull request, since a cold run takes
  ~55 minutes) and Android emulator (`ubuntu-latest`, KVM; nightly, dispatch, and a pull request
  touching the Expo scaffold, `pkg/devidp`, the login broker template, `kcl/render.k`, the
  mobile e2e or the lane itself). `scripts/mobile-device/run.sh ios|android` scaffolds a fresh
  mobile-only project from the forge built at the commit, runs `forge env up dev --device-host`
  (127.0.0.1 for the simulator, 10.0.2.2 for the emulator), builds a Debug dev client and drives
  `scripts/mobile-device/flows/` with Maestro: sign in through the built-in page and consent,
  relaunch keeps the session, sign out then credentials are asked again, and on Android a
  force-stop with the Custom Tab open. Needs no Docker (Zitadel and Postgres run as host
  processes; the optional ClickStack containers are skipped) and no provisioning beyond the
  hosted images; the same script runs on a laptop with a booted device. **Warn-first: not a
  required check and not part of `CI gate`** (a new lane warns before it gates; owner's call
  to gate it, after a run of green nightlies). Nothing waits on it: the PR check is
  control-plane's `pr` workflow, so read a red run's artifacts (logs, Maestro report,
  per-step screenshots, the api's auth events) from the run page.

**When a scheduled reporter misbehaves.** `scheduled-red.yml` and `expo-versions.yml` run only
on `main`; `gh workflow run <file>` checks one at once. A red schedule (or a newer Expo version)
gives one open issue with the failing jobs (or the versions), a second dispatch adds neither an
issue nor a comment, and an API it cannot read fails the run without touching an issue. To take
one out: `gh workflow disable <file>`, close the open issues with its label, and, for
`scheduled-red.yml`, revert the change that removed nightly.yml's `report` job or read the
nightly by hand: nothing else reports it.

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
save (`ci.yml`'s "Build-cache note"). Since 2026-12-02 a push to main runs only Windows on Actions, so only
the `windows` scope is still refreshed there; the Linux scopes age until a cleanup decides their fate. A PR's cache is visible to that PR alone, and PR
saves were evicting main's entries from the repository's 10 GB budget. Main saves four
build scopes, each from one job: `short` and `tools` (what a pull request restores) on
every push, `test` and `windows` (plus e2e-prepare) once per UTC day
(`restore-go-caches`' `refresh: daily`). Every other job restores one of those. When every
job saved its own scope on every push (~9.5 GB a push), main's saves evicted the pull
request's caches and Checks ran cold (400-620s against ~185s), so a new scope needs a
reason.
