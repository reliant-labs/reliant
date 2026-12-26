<!--
  forge repo notes, loaded into every agent turn: keep them short. Reliant
  injects forge's framework guide (internal/templates/project/reliant.md.tmpl)
  ahead of this file and the reliant-labs root reliant.md holds the rules shared
  by every repo; restate neither. Depth lives in docs/working-on-forge.md,
  docs/ci.md, docs/versioning.md and docs/releasing.md.
-->

## ⛔ You are running INSIDE forge — do not kill it

Your session is hosted by a forge process: never `pkill`/`killall forge`, `pkill -f forge` or any pattern-matched
kill, nor `kill` a PID you did not start. `forge env down <env>` / `--all` spares its own ancestors but stops every
OTHER stack it reaches: prefer `forge env down <env>` from the project you started. Clean up surgically (only
containers you created, `docker rm -fv <name>`; only PIDs you recorded); leaving a stack running is the correct
outcome. Detail: `docs/working-on-forge.md`.

## Philosophy

Forge scaffolds a production app from day 0 with seams an LLM can introspect; 80% get the happy path, the last 20%
are never disempowered. Read before proposing a design (each argued in `docs/working-on-forge.md`):

- **Production from day 0**, not a toy that graduates: what forge scaffolds is what runs in prod, configured differently.
- **Declarative over imperative**: state is declared in versioned files and converged; a setup step that must be run
  against a live system is a smell to design out.
- **Primitives, not modes**: no enum of blessed configurations; ship the real thing wired up, with seams to rewire it.
- **Working defaults, not empty ones**: scaffold values that make it RUN, replaceable by a one-line edit.
- **The 20% are never disempowered**: every default overridable, every generated file has an owned seam, no walls.
- **Never stand in for another tool**: never parse or emulate a Dockerfile or another tool's input; if docker or
  buildx is missing, fail naming the fix.

Package boundaries: `templates.Render` knows only the consumer-declared `selfDefaulting` interface, never a payload's
shape (`internal/templates/self_defaulting_test.go`; worked example in `docs/working-on-forge.md`).

## Semver at major 1, and the PR title is the changelog

A public surface (CLI commands, flags, exit codes, `--json`, `forge.yaml`/KCL schemas, `proto/forge` options,
generated-code contracts, lint rules) never changes incompatibly: keep the old path, deprecate it for at least 2
minors; removal waits for an owner-cut major (`docs/versioning.md`, "Semver at major 1"). The Go API of `pkg/` is
not one (owner, 2026-12-17): only reliant and control-plane import it, so change it in a minor with no deprecation
and fix their importers at the next pin bump; code nothing outside forge imports goes in `internal/`.

**Never edit `CHANGELOG.md` in a pull request** (`scripts/check-changelog-untouched.sh` fails it). The release writes
it from merged PR titles, so the title is the entry: `feat(scope): what a user can now do` → Added, a minor;
`fix(scope): …` → Fixed, a patch; anything else → Changed, a patch. `!` or `BREAKING CHANGE:` is refused in v1. A
comment saying "record it in CHANGELOG.md" means: say it in the PR title (`docs/releasing.md`).

## Formatting

Format with `task fmt:web` (`-- <file>...`, `-- --check`), never a bare `npx prettier`, which reformats untouched
lines and fails the Checks job (`CONTRIBUTING.md`).

## New lint rules warn before they gate

A new rule or lane, or a severity raised to error, gets a row in `internal/cli/lint/lint_rollout_table.go`
(`IntroducedIn: nextRelease` plus a `Grace` reason, never a version: the release that ships it fills that in;
tightening moves its ID from `shippedRules` to `newRules`). A rule that must gate on arrival is the owner's call: ask first. Detail:
`docs/working-on-forge.md`.

## A fix to a template a project owns ships a codemod

Changing a scaffold-once file's or an edited Tier-2 starter's template reaches only new projects, so it ships a
template-fix codemod (`registerTemplateFix` in `internal/codemod/templatefix.go`, version `releasekey.Next`) in the
same PR or right after; a cosmetic change needs none. Detail: `docs/working-on-forge.md`.

## Testing tiers

Cheapest tier first (full rules: `docs/ci.md`, "Testing tiers"):

1. **Every edit:** `task test:short -- ./internal/<pkg>/...`, only the packages you touched.
2. **Before committing:** `task test -- ./internal/<pkg>/...` (full mode, `-race`). For `internal/cli` name your
   tests: `task test -- ./internal/cli/ -run '^(TestA|TestB)$'`.
3. **Once, at the end:** `task test` plus `task test:e2e`, in the background (both exceed ~2 minutes).
4. **Before a PR:** `task lint:forge`: `forge lint` over forge with the pinned golangci-lint (main gate's `forge_lint`
   lane; `task lint` is golangci-lint alone). One lane while iterating: `task lint:forge -- --contract`.

- A test over 2s skips under `testing.Short()` (`t.Skip("<why>; runs in task test")`): gate, never weaken the assertion.
- A `-short` test must be cache-sound: if a child process reads repo files, skip under `-short` or stat the inputs.
- Never raise `task test:short`'s 300s timeout: find and gate the slow test.
- e2e: ports from `freePortE2E(t)`, state in `t.TempDir()`, no `t.Setenv`/`t.Chdir` in parallel tests; e2e-tagged
  tests are named `TestE2E*` and no untagged test may be.

## CI

control-plane's `pr` workflow checks the head merged onto main, reviews it and the bot squash-merges; no merge queue.
Open a PR with `../control-plane/scripts/pr-open.sh` (a draft goes ready with `scripts/pr-ready.sh` there): it first
runs the preflight, that check's fast steps on your pushed head merged onto main, and refuses on a failure. It is required
before every later push to an open PR too: `../control-plane/scripts/pr/preflight.sh` on the committed head.
Main is judged by control-plane's main-gate workflow on our runners (`task gate`, `gate:lint`, `gate:build`; where
`testing.Short()`-gated tests first run), its verdict a note on `refs/notes/ci-full`; a red opens `main-red: forge` and
stops the line. Actions runs only the Windows job on a push to main. Lanes, budgets, caches, Windows: `docs/ci.md`, "CI: what runs where".
