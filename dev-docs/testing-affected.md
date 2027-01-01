# Run only the tests your change can reach

```bash
task test:affected        # run them
task test:affected:plan   # print what would run, and why, without running it
```

`task test:affected` diffs your tree against the merge-base with `origin/main`
(committed, staged, unstaged and untracked files all count), works out which
tests can observe each changed path, and runs only those. It prints the reason
next to every selection, so a surprising test is one line away from its cause.

It is the first thing to run before pushing. It does not replace the full lane
(`task test`): that is what the release gate runs, and what a `go.mod` bump
needs (a forge pin bump alone selects by the forge packages it changes; "A
forge pin move", below).

It is also the test step of the **merge gate** (`task ci:merge`), whose other
half is the **release gate** (`task release:gate`) that runs everything on main
before a release: `dev-docs/merge-and-release-gates.md`.

## What runs

| Lane | Command it runs | Selected by |
|---|---|---|
| Go | `go test -short -timeout 5m <pkgs>` (cached, no `-race`) | the changed package, **plus every package whose test binary imports it** |
| web | `npx vitest run <files>` in `frontends/web/` | every vitest file that imports a changed module, transitively |
| mobile | `pnpm exec tsc --noEmit`, then `pnpm exec jest --testTimeout=30000` in `frontends/mobile/` (installing from its lockfile first when `node_modules` is missing or stale) | any file the native app or its Jest tests import, wherever it is (`frontends/mobile/`, `packages/app-core/`, `sdk/ts/src/`, a web fixture): the Jest files that reach it ("The mobile lane", below) |
| electron | `pnpm test` in `electron/` | any change under `electron/`, or a changed file an electron test names |
| forge-generate | `task generate:check`, first: forge.yaml's pinned `forge generate`, failing (and naming each file) if it changed anything | a change to something forge reads or writes: `proto/**`, `db/**`, a `contract.go` or `doc.go`, `internal/handlers/**` (not its hand-written `_test.go` files, which forge never reads), every generated file (`*_gen.go`, `*_gen.ts`, `*_gen_test.go`, ...), `gen/**`, `deploy/**`, `forge.yaml`, `buf.yaml`/`buf.gen.yaml` (`forgeInputs` in `rules.go`); `go.mod`/`go.sum` only when the change can alter what the generators write (below) |
| docs-generate | `task generate:docs:check`, second (in a heavy slot): every docs generator (`Taskfile.yml`'s `generate:docs`), failing (and naming each file) if it changed anything | a change to something a docs generator reads or writes (below) |
| web-build | `scripts/web-release-build.sh`: `NODE_ENV=production npx vite build` in `frontends/web/` into a temporary directory, then `.github/scripts/verify-bundle.mjs` (the release gate's webbuild, minus eslint and `tsc -b`) | a FULL web lane (its dependencies, lockfile or build config changed; reliant#2850) or the release build's own inputs (`webBuildInputs` in `rules.go`: `vite.config.ts`, `vite-plugin-*.ts`, `index.html`) |
| migration-order | `go run ./tools/test-affected migration-order`, first: fetches `origin/main` and fails a migration the branch added whose version is at or below main's newest (never applied; the migrator refuses to start on it, reliant#1399). Fails closed when `origin/main` cannot be fetched (`MIGRATION_ORDER_OFFLINE=1` to override) | any added or changed file under `db/migrations/` (a deletion cannot put a file below the head) |

The forge-generate lane is the merge gate's **generate** phase, run locally
(the merge gate runs only the affected `generate.hooks` when nothing forge
itself reads changed; this lane always runs the whole forge generate).
It leaves what it regenerated in your tree, so the fix is to commit those
files. It judges only what generate changes, not whether the tree is clean, so
your uncommitted edits are fine; do not edit files while it runs. Its blind
spot is a `//forge:` directive in a Go file other than `doc.go`.

The docs-generate lane is the gates' **docs** check, run locally: the merge
gate runs `task generate:docs` when the diff reaches a docs input, the release
gate runs the same `task generate:docs:check` on every release, and
`Taskfile.yml`'s `generate:docs` is the one list of docs generators (every task
that runs a `tools/docgen` program or `scripts/generate-mintlify-reference.py`). It exists because a hand edit to a
generated doc passed every local check: #1228 edited the generated
workflow-builder `SKILL.md`, the next regeneration reverted it, and #1230 had to
move the text into `tools/docgen/assembler`. Like forge-generate, it judges only
what regenerating changes and leaves the result in your tree: commit it, or, if
it reverted an edit of yours, put the text in the generator's source. What
selects it (`docGenInput` in `plan.go`):

- **Go a generator compiles**: code (or a `go:embed`ded file) of any package
  in the build deps of a `tools/docgen/*` package, taken from the same
  `go list` graph as the Go lane. `tools/docgen/cli` documents the whole
  command tree, so this is most of the module's non-test code. A `.proto`
  counts through the `gen/` package it regenerates. Test files and
  build-tagged files do not.
- **`docGenPaths` in `rules.go`**: the generators themselves
  (`tools/docgen/**`, the Mintlify script), the files they
  read at run time (`config/shortcuts.yaml`, the scenario `types.go`, the
  preset YAMLs, `docs/data/releases/**`) and every output
  (`generated/docs-source/**`, `docs/reference/*.mdx`, `docs/changelog.mdx`,
  `shortcutsData.generated.ts`, `field_descriptions.go`, the workflow-builder
  `SKILL.md`). `TestDocGenTargetsCoverEveryDocsGenerator` checks the list
  against the Taskfile's docs tasks and the generators' own sources, and checks
  that `generate:docs` names every docs generator and that the gates (and
  `ci.yml`) run the list instead of naming a docs task themselves.
- **`go.mod`/`go.sum`**, when the change can alter what a generator writes
  (next section).

**go.mod and go.sum in the codegen lanes.** Both lanes build against go.mod,
and forge generate ends with `go mod tidy`, but most go.mod changes are a
dependency bump no generator compiles, and each one ran the whole
`task generate:check` (237 CPU-seconds, ~3 minutes idle, over 5 under the
pipeline's load) to find nothing. So a go.mod or go.sum change selects a
codegen lane (`gomodgen.go`, the rule control-plane#4290 gave the pipeline's
check) when ANY of:

- a `github.com/reliant-labs/*` require moved: the forge pin (forge generate is
  that forge, and `cli.md` documents its commands), or this repository's
  `sdk/go`, which the sdk-aliases hook reads at run time;
- anything but a require line changed: `go`, `toolchain`, `tool`, `replace`,
  `exclude`, `retract`, `godebug`, the module line, a comment;
- `go mod tidy -diff` fails: forge generate's tidy would rewrite the files;
- a module whose required version moved (added, dropped or bumped) is in the
  build of one of the lane's generators, by `go list -deps`: for
  forge-generate, go.mod's `tool` packages (buf and the protoc plugins) and
  each `forgeHookGenerators` program; for docs-generate, each `tools/docgen`
  program. A move only hook generators compile runs only those hooks (the
  reason names them), as a hook generator's own code change does.

An `// indirect` flip is not a move (tidiness catches a wrong one), and a
go.sum change with go.mod unchanged moves nothing: tidiness alone judges it.
Anything the planner cannot read or run, and a what-if file list, selects
both lanes. go.mod's own row in the plan says which lanes it did not run and
why. The Go lane is unchanged: go.mod still runs it in full (below).

`-reach direct` (or `TEST_REACH=direct`) stops the Go fan-out after one hop:
the changed packages and the packages that import one by name. The plan lists
what it left out as `deferred`. `-go-reach-cap N` gives it a transitive budget:
when the packages `-reach all` would add number at most N, they are selected
too (the plan's `go.reach` is then `all`, `go.reach_cap` N). The merge gate runs
`-reach direct -go-reach-cap 20` (`MG_REACH_CAP`;
`dev-docs/merge-and-release-gates.md`). The default, `-reach all`, is the full
closure described below.

**Reach.** `-reach all` (the default, `task test:affected`) runs every Go
package whose test binary contains a change and every vitest file whose import
closure does. `-reach direct` (the merge gate) runs the changed Go packages and
their direct importers (and, within `-go-reach-cap`, the rest of the closure),
and the vitest files within two import edges of a
changed module (one edge for a hub, a module more than 60 test files reach in
two, and for every module when together they reach more than 150 at two:
`web.edges`); the rest are listed in the plan as `deferred` and run in the release
gate (dev-docs/merge-and-release-gates.md). The plan's `go.build` lists every
package whose build contains a change, for the merge gate's compile check.

**`run` options.** `-plan <file>` runs a plan an earlier `plan -json` wrote
instead of computing one. `-web-full all|reached` says what a FULL web lane
runs: `all` (the default, `task test:affected`) the whole vitest suite,
`reached` (the merge gate) only the files the plan lists (next section). `-test-budget auto|<duration>` times every Go test
(`go test -json`) and fails one the diff adds or edits that runs over the
budget, reporting the others (budget.go).

Knobs (environment): `TEST_BASE=<rev>` moves the diff base (a stacked branch),
`TEST_FULL=1` runs every lane in full; `task test:affected LANES=go,web` picks
lanes. For other
flags: `go run ./tools/test-affected -h` (`-json` prints the plan,
`-files a,b` or `-files @list.txt` asks "what if only these changed?").

## A FULL web lane in the merge gate

A FULL web lane means the rules cannot scope the change: `frontends/web/package.json`,
a lockfile, the vite or tsconfig config. The plan still lists, in `web.tests`,
the vitest files the diff's own web modules reach (at the merge gate's two-edge
cut). The merge gate runs exactly those (`run -web-full reached`), beside
`tsc -b` over every web source; the whole suite (1033 files, ~20 min on a
loaded host) stays in the release gate.

**Why this and not the alternatives** (decided 2026-11-13):

- **None, as before.** The fallback ran no vitest at all, so a source change
  queued with a change no rule can scope merged untested: #2669's 13 failures
  (CliLogin, DevicePairing, PairMachinePanel) reached main behind the queue
  entries for #2677 (`proto-vendor/controlplane/SOURCE`) and #2693
  (`frontends/web/package.json`), both FULL with #2669 ahead of them in the
  group. Replayed through the planner, each entry's plan lists all three files
  among 122 (they import the regenerated `organization_pb.ts`).
- **The whole suite.** It is the only run that judges the dependency change
  itself, but ~20 minutes is four times the queue's five-minute budget (owner,
  2026-10-28: slow suites gate releases), and the release gate already runs it.
- **The reached files (chosen).** The same selection the lane makes when no
  manifest changed, so a FULL fallback is never weaker than a scoped run of the
  same source diff. What it misses is a dependency bump that breaks a test no
  changed module reaches; that is the release gate's, as before.

## The mobile lane

`tools/test-affected/mobilegraph.go` follows imports from every module of
`frontends/mobile/` wherever they lead, including the `@/`, `#gen/`,
`@reliantlabs/app-core` and `@reliantlabs/sdk/client` aliases, so a new shared
import is covered with no list to update. A changed file runs the type-check
plus the Jest files whose import closure contains it; a file only tsc sees (a
type-only import, a screen no test imports) runs the type-check alone. Its
manifest, lockfile, Jest, Babel, Metro, tsconfig and `app.json` files, its test
setup, the shared packages' manifests, `.nvmrc`, an unclaimed path and a shared
import the graph cannot resolve run the whole suite.

The 30s test timeout replaces Jest's 5s, which a loaded host overruns. The
blind spot is a Jest file that reads a repository file by path instead of
importing it: none does today.

The whole suite is 91 files, 603 tests: 20s of Jest on a loaded 2027 Mac, 65s
under a load average of 280; tsc 7s; the frozen install 6s with a warm pnpm
store. The release gate runs all of it on main (`test-mobile`, `task
test:mobile`), so two changes that each pass here and break together stop the
next release.

## The rule table

A changed path is matched against these rules (`tools/test-affected/rules.go`),
and also mapped to its Go package and to the tests that name it. A path that no
rule claims and no Go package owns runs **everything** (fail-safe).

| Changed path | Effect |
|---|---|
| a `.go` file | its package + reverse dependencies (test binary imports it); packages that walk every Go file (`architecture`, `features`, ...: a test file that walks the tree, lists it with `git ls-files`, or follows imports from the root with `os.ReadDir` and `parser.ParseFile`, filtering on a Go suffix such as `".go"` or `"_test.go"`; one that walks a tree of its own opts out with `test-affected:not-a-tree-walker` in a comment). `go run ./tools/test-affected walkers` lists them with their walking tests, which control-plane's PR check runs on any Go change (`guards-walkers`); a walker selected only for walking runs just those tests (`go.run`) |
| a `_test.go` file | only its own package |
| a Go file behind a build tag (`e2e`, `live`, ...) | nothing: `go test -short` does not build it |
| a file a package `go:embed`s | its package + reverse dependencies, like code |
| a file a Go test names in a path literal (`deploy/...`, `config/...`) | only the packages that name it |
| `db/migrations/**`, `internal/db/migrations/**` | the packages with DB-backed tests (the migrations reach them through `go:embed`, which the import graph does not see). They run in the same `-short` step as everything else: each test copies a migrated template on forge pgtest's server, which needs no configuration |
| `proto/**/*.proto`, `proto-vendor/**/*.proto` | its generated Go package and the vitest files importing its `_pb.ts` |
| `frontends/mobile/**` | the mobile lane (above); Markdown, ESLint and Prettier config select nothing |
| `frontends/web/src/**` module | the vitest files importing it (import graph below) |
| `frontends/web/src/**/*.test.ts(x)` | that test only |
| a file a web or electron test reads at run time | those tests |
| `frontends/web/e2e/**` | nothing (Playwright is separate) |
| `electron/**` | the electron lane |
| `docs/**`, `**/*.md`, `.github/**`, `research/**`, lint config | nothing, unless a test names the file |
| `ci/quarantine/**` (the flake quarantine) | nothing, unless a test names the file: an entry only adds to the `-skip` every gate's go test applies (`scripts/quarantine.sh`) |
| `go.mod`, `go.sum`, `tools/tools.go` | **Go: full** (`go.mod`/`go.sum` also run forge-generate and docs-generate when a generator can see the change, above), unless the diff is a forge pin move alone (next row) |
| a forge pin move alone: `go.mod`'s forge require, forge's `go.sum` lines, `forge.yaml`'s `forge_version`, and nothing else in those three files | Go: the packages that contain (or, under `-reach direct`, import) a forge package whose build changed between the two forge versions, and what names the files; forge-generate and docs-generate: full (below) |
| `package.json`, lockfiles at the root | **web and electron: full** |
| `frontends/web/package.json`, `vite.config.ts`, `tsconfig*.json`, `tailwind`/`postcss` config, `frontends/web/src/test/setup.ts` | **web: full** (the merge gate runs the reached files; above) and the renderer's release build |
| `buf*.yaml` (root) | forge-generate only: the code it generates is in the diff and selects its own tests, or the no-op check fails |
| `Taskfile.yml` | **forge-generate and docs-generate: full** (the tasks they run); the test lanes do not run through the Taskfile |
| `forge.yaml` (the forge pin) | Go and forge-generate: full (Go narrows on a forge pin move alone, above) |
| `proto/**`, `proto-vendor/**` that is not a `.proto` | **Go and web: full** |
| `proto-vendor/controlplane/SOURCE` (the vendored tree's control-plane commit) | forge-generate only: no generator reads it, and a re-vendor's protos select their own clients |
| a deleted web module | the vitest files that still reach it (the graph resolves specifiers against the base tree's files too); its importers changed too and select their own |
| anything else | **everything: full** |

**A forge pin move.** A forge bump (`task pin:forge`) moves go.mod's
`github.com/reliant-labs/forge` require, that module's `go.sum` lines and
`forge.yaml`'s `forge_version`. Running the whole Go lane for it took
reliant#3645's merge gate 41 minutes, and ran reliant#3711 out of the merge
queue's 45-minute timeout. So when those three files change in exactly those
lines (`detectForgePin` in `tools/test-affected/forgepin.go`; a `go` or
`toolchain` line, a `replace`, or any other module's require or `go.sum` line
does not count), the planner fetches forge's source at both versions (`go mod
download`, from the module cache when it is there) and marks a forge package
changed when a file its build reads differs: a non-test source of its
directory, a cgo or assembly file, or anything under a `//go:embed` pattern's
literal prefix. A forge package that imports a changed one, within forge, is
changed too. Each changed forge package is then a code change like one of this
module's: the packages whose test binary contains it run (under `-reach
direct`, the merge gate's, those that import it by name, plus the transitive
ones within `MG_REACH_CAP`), and each selection names the forge package and
the two versions. Anything else, or any failure to tell (a download that
fails, forge's own `go` directive moving), keeps the Go lane full and says why
in its reasons. forge-generate and docs-generate run in full regardless: the
pinned forge regenerates, and its no-op check catches drift.

What no selected test covers is still compiled. The merge gate's `build`
phase compiles every package whose build contains a changed forge package
(the plan's `go.build`), and its `testbuild` phase compiles every test
package the change reaches that was not selected (`scripts/test-build.sh`), so a
forge API change that breaks a package with no selected test fails the merge
gate. The release gate on main runs the whole Go lane for every pin bump, as
for every change.

**Lockfiles.** Every lane tests against the `node_modules` already on disk,
so none of them notices a lockfile a frozen install would reject. When a diff
changes a `package.json`, `pnpm-lock.yaml` or `pnpm-workspace.yaml` of a Node
project (`npmProjects` in `tools/test-affected/plan.go`: the root,
`frontends/web`, `electron`, `tools/protoc-gen-es`, all pnpm), the runner first
runs `pnpm install --frozen-lockfile --lockfile-only --ignore-scripts` there
(~3s; it validates the lockfile against the manifest and writes nothing),
provided a lane that installs from that project is enabled. #1343 shipped a
lockfile every fresh install rejected ("Missing: zone.js from lock file") with
every local test green. The gates and CI install with a plain frozen install
for the same reason: an `npm ci || npm install` fallback repaired the drift on
the runner and hid it.

**Missing or stale `node_modules`.** Before any test, the runner installs
`frontends/web` (when a web or web-build step runs) and `electron`
(when its lane runs) with a frozen `pnpm install`, when their
`node_modules/.modules.yaml` is missing or older than `pnpm-lock.yaml`: the
rule `scripts/merge-gate.sh` installs by, so the merge gate's run finds nothing
to do (`tools/test-affected/nodedeps.go`). A fresh worktree otherwise failed
the web lane with vite's `Could not resolve '@vitejs/plugin-react'` and named
nothing about the install.

## How the selection works, and where it errs

**Go.** `go list -test -json ./...` gives each package's test-binary
dependency set; a package runs when that set contains a changed package. This
is exact for compiled code. The inexact part is data a test reads from disk: the
selector scans each package's Go sources for string literals that name a tracked
repo path (`filepath.Join(root, "deploy", "kcl")`) and selects those packages
when that path changes. It over-approximates on purpose: a test run for no
reason costs seconds, a test wrongly skipped costs a red main.

What counts as naming a path (`scanSources`, `literalCandidates` in
`tools/test-affected/graph.go`):

- **A `filepath.Join` / `path.Join` is judged by its anchor**, the first
  argument, because that is the directory the literals after it are relative to
  (package string constants count as literals):
  - joined from the first argument on, the path is relative to the package
    directory, where `go test` runs: `filepath.Join("..", "..", "frontends", "web", "src")` in
    `internal/grpc` names `frontends/web/src`;
  - joined onto the repo root, it names that path under the root:
    `filepath.Join(repoRoot(t), "scripts", name)` names `scripts/`. The root is
    whatever the package's sources derive from `os.Getwd()`,
    `runtime.Caller`, `filepath.Abs("<relative>")`, a `".."`,
    `git rev-parse --show-toplevel`, or a function, variable or struct field
    that returns or holds one of those (`rootfacts.go`);
  - joined onto anything else (`t.TempDir()`, a fixture's checkout, a parameter)
    it names a directory outside the repo and is **no read at all**:
    `filepath.Join(ws, "web")` builds a fixture's `web` checkout, not a read of
    `frontends/web/`. Before this rule such fixtures made every web-only diff run their
    Go packages.
- **Any other literal is judged alone**: a multi-segment one that is a tracked
  file or directory (`"deploy/kcl/main.k"` in a table) is a read wherever it is
  used, and a bare word (`"web"`, `"db"`) only when it is a file at the repo
  root (`"go.mod"`) or the lone literal argument of another path call
  (`readTree(root, "deploy")`).

**Web.** vitest's own `related` mode builds the same graph by transforming every
test file: `vitest list --changed` took 65 seconds of wall time and 26 seconds of
CPU just to name the files, before running any, on a loaded machine.
`tools/test-affected/webgraph.go` scans quoted
`./x`, `../x` and `@/x` specifiers instead, so the graph takes milliseconds and
`vitest run` gets an explicit file list. Every quoted specifier is an edge, whether
it is an `import`, `import()`, `vi.mock()` or `import.meta.glob`, **except**
`import type` / `export type ... from`, which `verbatimModuleSyntax` erases:
without that, a type import of a hub module (`routeSchemas.ts`) made one
leaf change select 523 of 750 test files. The result was checked against vitest's
own `related` selection for five changed files (`logger.ts`, `transport.ts`, `ChatMessage.tsx`,
`deliveryScope.ts`, a test file): it was a superset every time, with nothing missing
(it also selects the tests that read whole directories of `frontends/web/`, which vitest
cannot see).

**Known blind spots** (both directions are over-selection except these):

- A Go test that builds a path at run time from non-literal parts reads a file
  the scan cannot name. It still runs when its own package or a dependency changes.
  So does one that joins literals onto a root it was handed as a parameter
  (`func readUnder(root string) { filepath.Join(root, "web") }`): a parameter
  is not traced back to its callers, so name the path in the caller, or join it
  onto `repoRoot(t)` where it is read.
- A web test that reads a file through a variable path. The marker scan
  (`readFileSync`, `readdirSync`, `process.cwd()`, `__dirname`) selects any test
  that reads files and names the changed file as a literal.
- **The visual baseline is outside the affected tier, by design.** Its data is
  the shop fixture pack (`frontends/web/src/fixtures/shop/**`), the one world
  the public demo, the hosted preview and the screenshots share, served in the
  page by fixture mode. So an edit to the pack (its story, a handler, an
  overlay in `shop/overlays.ts`) moves visual baselines as surely as a styling
  change does, and no Go or vitest lane here notices: the merge queue's
  `visual` lane (compare only) does, and fails the entry. So a PR that touches
  `src/fixtures/shop/**` or `src/fixtures/{install,outside,transport,overlay}.ts`
  runs `task test:web:visual` itself and commits the baselines it moves
  (`frontends/web/e2e/visual/README.md`).

## Gates and CI: which tests run where

`task test:affected` is the local inner loop. Before a merge and before a
release, the two gates run (`dev-docs/merge-and-release-gates.md`):

| Gate | Go | Everything else |
|---|---|---|
| **merge** (`task ci:merge`) | this selector with `-reach direct -go-reach-cap 20`, `-short`, cached, no `-race`: the changed packages and their direct importers, and the whole closure when it adds at most 20 | the web and electron lanes this selector picks (a FULL web lane: the reached files), `go build ./...`, a compile of every test package it reaches (`scripts/test-build.sh`), `forge lint --scope <changed dirs>` (the merge queue too), `forge lint`'s fast whole-project lanes on every diff (`--graph --closed-sets --proto-format --secrets --runbooks --test-waits ...`: merge-gate.sh's `projectlint_lanes`), golangci-lint over the changed packages and again under their build tags (`scripts/golangci-changed.sh`), the renderer's release build on a web dependency or build-config change, and the forge-generate / docs-generate / migration checks when their inputs changed |
| **release** (`task release:gate`) | `task test`: every package, `-race -count=1`, no `-short`, so every slow test runs; then `task test:integration` and `task test:e2e` | unscoped `forge lint` (golangci-lint, buf, the frontends), `go vet`, `task generate:check`, `task generate:docs:check` |

Nothing the merge gate skips is deleted; it runs in the release gate, and a
release can only be cut from a commit the release gate recorded green.

`task ci` (`forge ci gate`, the local whole-project gate) picks its Go tests
with forge's own affected mode, not this selector: forge.yaml's `ci.gate`
(`affected_readers`, `affected_ignore_keeps_readers`, `affected_modules: auto`,
and `affected_rules` mirroring `rules.go`: the tree walkers, a proto's
`gen/<dir>` and its importers, a migration's DB-backed packages) selects the
same Go packages this selector does. An SDK manifest change (`sdk/go/go.mod`)
runs the SDK module's whole suite in a `test-mod-sdk-go` row and the root
publishing guards that name it (`internal/buildmode`; forge#3837).
`TestForgeGateListsEveryTreeWalker` keeps the walker list in step with
`go run ./tools/test-affected walkers`. This selector still runs `task ci`'s
web, mobile, electron and docs-generate rows.

GitHub CI (`.github/workflows/ci.yml`) is a thin wrapper over the same tasks,
so it cannot disagree with a local run:

| Event | Job | Runs |
|---|---|---|
| `pull_request` | `Merge gate` | `task ci:merge -- --base <the PR's base>`, then `task test:flake` and `task ci:repo-checks` |
| push to `main`, nightly `schedule` (06:17 UTC), `workflow_dispatch` | `Release gate` | `task release:gate -- <sha>`, which records its verdict as a git note (`refs/notes/release-gate`) when the ref is `main`, then `task ci:repo-checks` |

- **The lanes no gate covers** run beside them, selected by
  `scripts/ci-lanes.sh` (`task ci:lanes`): the renderer's release build and
  `verify-bundle` (`task build:web:verify`) on a change under
  `frontends/web/`, the root Node manifests, `electron/release.config.json` or
  `verify-bundle.mjs`; Playwright (`task test:web:e2e`) on `frontends/web/`
  changes that are not unit tests; the electron package (`task
  build:electron:smoke`) on `electron/` or the web build config; and the
  vendored control-plane contract (`task contract:controlplane:check`: the tree
  is the export of the control-plane commit its `SOURCE` declares, and that
  commit is on control-plane main) on `proto-vendor/controlplane/`. Off a pull
  request every lane runs, except the control-plane contract, which judges only
  a push that changed what it checks. control-plane moving ahead is never a
  failure here: `.github/workflows/cp-contract-drift.yml` keeps one
  `cp-contract:drift` issue open while main's copy lags. A change to CI itself (`ci.yml`, `.github/actions/`,
  `ci-lanes.sh`, `Taskfile.yml`) runs every lane.
- **New and changed tests run three times.** `task test:flake`
  (`scripts/test-flake.sh`) runs every Test function the diff adds or edits
  with `-short -count=3`, through forge's flake gate (`forge test flakes
  gate`, which records the run; forge.yaml grades `flake-check: error`). The
  nested sdk/go module's tests, outside the root module forge's gate reads,
  are named by `tools/test-affected changed-tests` and run from that module.
  A test that fails on a repeat is a flake: delete it
  (rewrite it as a new deterministic test if it is worth having), never
  re-run it.
- **The gates' test lanes are recorded.** The merge gate's affected Go tests
  (lane `short`, with coverage) and vitest files (`web-affected`, results
  only), and the release gate's `task test` (`unit`), `task test:web`
  (`frontend`, with v8 coverage), `task test:integration` and `task test:e2e`,
  run through `forge test capture` (`scripts/test-capture.sh`) into
  `.forge/tests/runs/`; `forge test report` summarises a commit's runs and
  main uploads them (ci.yml's `test-upload`). The record never changes a
  verdict; `FORGE_TESTS=off` turns it off. A test that lists the repository
  tree must skip `.forge/` (and hidden directories): each recorded run adds a
  directory there, which would otherwise key its cached result on every run.
- **`CI result`** is the run's single verdict: green when every job that ran
  passed, and the tier's gate ran. On a PR a lane the change does not reach is
  skipped, which is fine; off a PR every lane but the contract must have run.
- **DB-backed tests run in every tier**, `-short` included, and never skip.
  Each test gets its own copy of a template database on forge pgtest's server
  (`internal/db/testutil.go`): an embedded Postgres of the major `forge.yaml`
  declares (`database.postgres_version`), shared by every test process on the
  machine, or `FORGE_TEST_POSTGRES_URL`'s server, which must run that major.
  Tests never read `DATABASE_URL`, and CI runs no Postgres service container.
- **A slow test runs only in the release gate.** A test that takes more than
  about two seconds under `-short` calls `testkit.Slow(t, "<why>")` (or an older
  `testing.Short()` skip). Gating is for tests that are inherently slow: a NATS
  cluster (`*_Cluster_*`), a real subprocess or a daemon that must outlive a
  kill. A test that is slow because it waits out a production timeout or
  backoff should be made fast instead (inject the duration through a
  package-level var or an option) so it keeps running before every merge.
- **To run the release tier before merging**, run the package without
  `-short` (`task test -- ./internal/<pkg>/...`), or run the whole gate on a
  commit: `task release:gate -- <sha>` (`RG_ONLY=test-go,integration` for a
  subset, never recorded), or `gh workflow run ci.yml --ref <branch>`.
- **A red main is surfaced.** `gate-health.yml` audits main's newest CI run
  after every run on main, and keeps one issue labelled `ci:main-red` open while
  it is red. It also fails unless that run's `Release gate` job ran and passed.
- **A red schedule is surfaced.** `scheduled-red.yml` (twice a day) keeps one issue labelled
  `ci:scheduled-red` per workflow whose newest scheduled run is red, ci.yml's nightly
  included; only that schedule's next green run closes it. A new scheduled workflow is
  covered with nothing to add.
- **license-gate and Pin Drift** (`task licenses`, `task pin:drift`,
  `task pin:ancestry`) run on a PR only when it touches a dependency manifest,
  a lockfile, the pin or their own scripts; on main, always.
- **Caches are saved only on main.** A PR restores main's caches and never
  saves its own: a PR-scoped cache is unreachable from any other ref. The
  `Go package cache` job (pushes to main) saves the `-trimpath` compile of every
  package (`task build:packages`), which every job's `go` reuses in any
  checkout; the release gate saves the embedded Postgres binaries pgtest boots.

## Parallelism and timeouts

- **vitest** (`frontends/web/vite.config.ts`): one worker per core, capped at 8, and the
  5-second test timeout scales 1x to 6x with the one-minute load per core. On an
  idle machine nothing changes. Under load (many agents share the box) a "timed
  out in 5000ms" is the machine, not the code. `VITEST_MAX_WORKERS` and
  `VITEST_TIMEOUT_MS` override both.
- **go test**: `-p` defaults to `GOMAXPROCS`, which is right when one `go test`
  runs. Pass `go run ./tools/test-affected run -p N` to lower it when several
  agents run builds at once.

## Changing the selector

`tools/test-affected` is a plain Go package with table tests
(`plan_test.go`). A change to it selects its own tests, like any package. The
rules live in one table in `rules.go`; add the path there and a test row here.
