<!--
  forge repo notes. Reliant injects forge's live framework guide
  (internal/templates/project/reliant.md.tmpl) ahead of this file because this
  repo has a forge.yaml, so none of that belongs here. Keep this file to what is
  true of working ON forge itself, and short: it is in every agent turn. Detail
  lives in docs/ (docs/ci.md, docs/versioning.md, docs/releasing.md).
  In the reliant-labs multi-repo project the root reliant.md holds the rules
  shared by every repo; do not restate them here.
-->

## ⛔ You are running INSIDE forge — do not kill it

The agent session reading this is itself hosted by a forge process. Commands
that stop forge, or that match processes by name, terminate **your own
session** and every agent working alongside you; nothing gets reported back.
Never run `pkill forge`, `killall forge`, `pkill -f forge` or any
pattern-matched kill, nor `kill` against a PID you did not personally start.

`forge env down <env>` / `--all` will not stop the process running it or any
of its ancestors (it walks its own parent chain first and reports what it
skipped), but it still stops every OTHER stack it reaches, including ones other
agents depend on: run `--all` only when you mean every stack on the machine, and
prefer `forge env down <env>` from inside the project you started.

**To clean up, be surgical.** Remove only containers you created, by explicit
name (`docker rm -fv <name>`: `-v` also removes the anonymous volumes every
image that declares a `VOLUME`, postgres included, leaves behind). Stop only a
PID you started and recorded; leave every pre-existing container, process and
stack alone (another agent almost certainly depends on it). **Leaving a stack running is the correct
outcome**: it costs a little memory; a pattern-kill costs the session, the other
agents, and the work.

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

## Semver at major 1, and the PR title is the changelog

forge follows real semver with its major fixed at 1 (owner, 2026-11-05): a
public surface (`pkg/` API, CLI commands, flags, exit codes, `--json` shapes,
`forge.yaml`/KCL schemas, `proto/forge` options, generated-code contracts, lint
rules) never changes incompatibly; keep the old path working, deprecate it for
at least 2 minors, and leave removal to a major only the owner cuts. Policy, the
gates that enforce it (`internal/apigate`, `scripts/semver-next.sh`) and what a
major must ship: `docs/versioning.md`, "Semver at major 1".

**Never edit `CHANGELOG.md` in a pull request.** `scripts/release-forge.sh`
writes it at release time from the merged PR titles (the same section becomes
the GitHub release notes); per-PR edits under `[Unreleased]` conflicted at every
merge, so `scripts/check-changelog-untouched.sh` fails a PR that touches it
(`release/*` branches and the `chore: release vX.Y.Z` commit are exempt). So the
PR title is the changelog entry and sets the version, in conventional-commit form:
`feat(scope): what a user can now do` → **Added**, a **minor**;
`fix(scope): what no longer breaks` → **Fixed**, a patch; anything else
(`refactor`, `docs`, `perf`, `chore`, …) → **Changed**, a patch. A breaking title
(`feat(scope)!:` or a `BREAKING CHANGE:` footer) is **not allowed in v1**: the
release train refuses to cut over it and names the PR. A doc comment that says
"record it in CHANGELOG.md" means: say it in the PR title. Detail:
`docs/releasing.md`, "CHANGELOG.md and the GitHub release notes".

## Format with `task fmt:web`, never a bare `npx prettier`

A bare `npx prettier` uses your machine's prettier, which reformats lines you
never touched and fails the Checks job. `task fmt:web` (changed files since
`origin/main`; `-- <file>...` for named ones, `-- --check` to report) runs
`scripts/prettier.sh` with the version and file selection of the prettier hook
in `.pre-commit-config.yaml` (held equal to `templates.PrettierVersion` by
`TestPrettierVersionIsPinnedEverywhere`).

## New lint rules warn before they gate

A new lint rule or lane, or a severity raised from warning to error, must not
turn a consumer's gate red the day they pin the release that ships it. Every
rule `lint.rules` can grade has a row in `internal/cli/lint/lint_rollout_table.go`:
`IntroducedIn` is the release it ships in (the one after `VERSION`), `GatesFrom`
the release after that. Below `GatesFrom` a project sees the findings as warnings
with a "new in vX; gates from vY" note, in every output mode; at `GatesFrom` they
gate. `lint.rules` still wins (`{rule: error}` opts in early, `{rule: warn}`
extends the grace). `TestEveryGradableRuleDeclaresItsRollout` fails a rule with
no row. Tightening an existing rule is the same act: move its ID from
`shippedRules` to `newRules` with the tightening release. A rule that must gate on
arrival breaks every pinned consumer: that is the owner's call, so ask first.
Mechanism: `internal/cli/lint/lint_rollout.go`; consumer-facing: the `ci` skill.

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

Run the cheapest tier that answers your question (full rules: `docs/ci.md`,
"Testing tiers"):

1. **Inner loop — every edit:** `task test:short -- ./internal/<pkg>/...`, naming only the packages you touched (`go test -short`, cached, no `-race`).
2. **Package-targeted — before committing:** `task test -- ./internal/<pkg>/...`. Full mode (no `-short`, with `-race`) for the packages you touched, so the gated slow tests run too. **`internal/cli` is the exception:** its whole full lane does not finish inside the 45m package timeout on a loaded shared host (CI splits it 4 ways, `scripts/ci-test-full-shard.sh`), so name the tests you touched: `task test -- ./internal/cli/ -run '^(TestA|TestB)$'`. Main's sharded run covers the rest.
3. **Full gate — once, at the end / main's CI:** `task test` — the whole module in main's three CI lanes from `scripts/ci-test-packages.sh` (unit and `internal/cli` under `-race -count=1`, the guards at `-p 1` without `-race`), each with its own hang budget (15m / 45m / 30m) — plus the e2e corpus: `task test:e2e` (`go test -tags e2e -count=1 -timeout 60m -run '^TestE2E' ./internal/cli/`; narrow it with `task test:e2e -- -run <regex>`). The e2e tests are `t.Parallel()` (independent projects in separate temp dirs, forge binary built once via `sync.Once`), so wall-clock is roughly the slowest fixture. Run it in the background: the full lane, `internal/cli` / `internal/tierguard` in full mode, and the e2e corpus all exceed ~2 minutes.

- A test over **2s** skips under `testing.Short()` (`t.Skip("<why>; runs in task test")`) or bypasses its slow side effect; gate, never weaken the assertion. A fixture that waits on something it never needed is a fixture bug: fix it.
- A test that runs under `-short` must be **cache-sound**: repo files read by a child process (`go build`, `git`, `kcl`, `node`) are invisible to Go's test cache, so such a test skips under `-short` or opens/stats those inputs itself.
- A package over `task test:short`'s 300s timeout has grown a slow test: find it and gate it, never raise the timeout.
- e2e tests: ports from `freePortE2E(t)`, all state in their own `t.TempDir()`, no `t.Setenv`/`t.Chdir` in parallel tests. **e2e naming is load-bearing:** a test in an e2e-tagged file is named `TestE2E*` and no untagged test may be (`internal/e2eshard` fails the shards otherwise).

## CI

A forge PR is landed by control-plane's `pr` workflow: its check runs on the head
merged onto current main, the head is reviewed, and the Reliant bot squash-merges
on a pass. Open the PR non-draft, report its URL and stop; never merge, label or
release yourself (release is control-plane's `rc-train`; `release:asap` ships
sooner). There is no merge queue; a push to main runs the slow tier, and a red
there opens `main-red: forge`, which stops the line. A test gated by
`testing.Short()` therefore first runs on main. What runs in which lane, the
fast-tier budget, caches, vet and Windows: `docs/ci.md`, "CI: what runs where".
