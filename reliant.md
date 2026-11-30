IMPORTANT: Reliant has launched and follows real semver, with the major locked at 1 (owner, 2026-11-05). Users and their daemons, Electron apps, SDKs and workflows run older releases than the server, so **a change must stay backwards compatible**. Never break a public surface within v1. The public surfaces are proto/RPCs, the CLI, config and workflow YAML, the DB schema, and the SDK. To replace something, add the new path beside the old one, mark the old one deprecated, and keep it working. It is removed only in a future major, which only the owner decides. A `feat` PR makes the next release a minor, and anything else makes it a patch. A `!` title or a `BREAKING CHANGE:` footer is refused at the release cut. The merge gate fails a `buf breaking` proto change, and a migration that declares `forge:breaks-rollback`, unless the owner accepted it with `breaking:approved` / `migration:breaks-rollback-approved`, applied by the owner or by the Reliant bot on the owner's instruction (owner, 2026-11-19); no other account's label counts.

Forge-compliance work follows the same v1 compatibility rules: retain compatibility paths while adopting native shapes. The approval labels above are gate exceptions, not permission to break v1 compatibility; never add them yourself. Server-declared minimum client versions and upgrade/reload notices do not make an incompatible change backwards compatible. Any proposal to remove a public compatibility path must wait for the owner's decision on a future major release, not a breaking window on v1.

IMPORTANT: **we always** need to recover gracefully, to allow conversations to continue.

## Engineering disposition

For consequential decisions — architecture, public APIs, schemas, lifecycle, anything that ships and is hard to change later — reason to the production-grade, durable solution first, not the quick fix. Before building a non-trivial design, name the realistic alternatives and the trade-off, and devil's-advocate the chosen approach **including your own proposals**; bias toward the coherent design that won't hit a ceiling.

**Don't manufacture urgency.** There is almost never real time pressure — user frustration usually means you haven't converged on the right thing, not "go faster / cut corners." Commit to the right design and ship it decisively; never rationalize a hack with invented pressure. When tempted by a shortcut, the question is "is this correct?", not "is this faster?"

Skip this depth for trivial/mechanical work — there, just do it.

## Architecture

Reliant is a **multi-tenant distributed system** with three server roles — **API server**, **worker**, and **daemon gateway** (`reliant server api|worker|gateway`) — plus the **daemon**. There is no all-in-one server process.

- We use **NATS** to send messages to the tools daemon.
- The **API server**, **worker**, and **daemon gateway** do **not** have access to the user's filesystem. Only the **daemon** does.
- The **daemon may not run on the same device as the user**, so do not assume local-device or same-machine access patterns outside the daemon boundary.

## Running reliant to build reliant

`forge env up dev` in this checkout runs the product alone (`deploy/kcl/dev/`): api, worker and gateway under air, the `frontends/web` Vite server, and forge host Postgres 16, NATS and Temporal; no control plane, no docker, no k3d. `forge env up dev` in `../control-plane` is the full platform (billing, LLM gateway, managed workspaces, Electron) and needs k3d. There might be 10 stacks running at a time, one per worktree, each on its own 100-port block with its own data: never assume a port. `./.reliant/tools/port-info.sh` (`--cp` for control-plane's) or `forge env config dev` prints them.

- You **cannot** simply kill or pkill reliant processes — you might be killing yourself, not the intended task. `forge env down dev` stops only the stack of the checkout it runs in.
- Air and Vite hot-reload, so you typically don't need to kill anything, **ever**.
- You are often working in a worktree: keep edits in that worktree. When looking for a file, check both your worktree and the main git worktree.
- `task --list` names every task; each runs the forge `forge.yaml` pins, never whatever `forge` is on PATH (`scripts/forge.sh`: a forge at the pin, else `reliant forge`, else `go run`). Go tests that run forge take it from `forgetest.Pinned(t)`.

## Database (Postgres only)

- Migrations are forge migrations in `db/migrations/` (`<YYYYMMDDHHMMSS>_<name>.up.sql`, forward only, applied by forge's migrator). Create them with `task db:migration NAME=<name>` — never hand-write the version. Each one says whether the previous release survives it: `-- forge:backward-compatible — <why>` (the default; expand/contract) or `-- forge:breaks-rollback <why>`, enforced by `forge lint --migration-safety`. One file runs as one transaction; a `CREATE INDEX CONCURRENTLY` must be the only statement in its file (see `internal/db/SCHEMA.md`).
- The forge ORM projects the applied schema into `internal/store`: after a migration run `task generate:forge` (`task generate:check` fails if you forgot) and commit what it writes. Queries live in `internal/store/<entity>_repo_ext.go`; `internal/db` is the hand Repository facade over them (rules: `internal/db/SCHEMA.md`). There is no sqlc.
- Key tables: `chats`, `messages`, `message_content_blocks` (text, tool calls), `workflows`, `projects`, `worktrees`.
- Each dev stack has its own reliant database, named by `forge env config dev`: this checkout's stack runs one on its port block; control-plane's is on its docker-compose Postgres, **localhost:5434**, holding real data — read-only, never drop or mutate it.

## Logs

Every log — backend, browser console, Electron — is under `.forge/logs/dev/` of the checkout that ran `forge env up dev`: `./.forge/logs/dev/` for this checkout's stack, `../control-plane/.forge/logs/dev/` for control-plane's (`reliant-temporal-worker.log` = tool execution / call_llm / spawns, `reliant-api-server.log` = RPC handlers, `frontend_web.log` / `frontend_reliant-web.log` = UI `[browser:<level>]` lines). Never add another log location. Load the `dev-logs` skill before debugging: full file map, DB queries, and how to prove a sink is live before trusting a zero-hit grep. `./.reliant/tools/log-search.sh` greps them.

## Merging to main: the `pr` workflow merges, you open the PR and stop

Two local gates (`dev-docs/merge-and-release-gates.md`): the **merge gate**, `task ci:merge` (`scripts/merge-gate.sh`: affected tests `-short` with direct importers, and transitive ones when they add at most 20 packages, `go build`, a compile of every test package, scoped `forge lint` plus its whole-project graph/closed-sets/proto-format lanes, generate/docs checks when their inputs changed), which is an affected-only local check and the engine whose phases the PR check calls; and the **release gate**, `task release:gate`, before every release.

**There is no GitHub merge queue** (removed 2026-11-28), no self-hosted GitHub runner and no `merge_group` run. `main`'s ruleset
requires one check, `Reliant review` (the review marker on the exact head; `hold` or `needs:human` turns it red). A PR is landed by control-plane's
**`pr` workflow** (`.reliant/workflows/pr.yaml`, `docs/pr-pipeline.md`, "How a change lands"):
`scripts/pr/check.sh` runs on **your head merged onto current main** (formatting, `go vet`, this repo's golangci, lint and
projectlint phases, generate/docs drift, `go test -short` over the changed packages, the web gate's `tsc -b`, vitest files, demo bundle and
release build its plan selects, and the slow and script-reader tests the diff reaches), then the head is reviewed, a fixer repairs a
failure (3 rounds), and on a pass **the Reliant bot squash-merges it directly**. The full suite runs on main after the merge and
gates the release, never the merge. **Approval is a check, never a label** (owner, 2026-11-20): the `review:*` labels are markers
only, and a label grants authority (`release:asap`, `merge:priority`, `main-red:fix`) only when the bot or the owner applied it.
While a `main-red: reliant` issue is open, only a trusted fix or revert merges; your passed PR is held (`red:held`) and merges
within one reconcile pass of the issue closing, with no re-review. A label `ci:run` (then push) runs the fast tier in GitHub Actions on the PR if you want it.

**GitHub identity (owner, 2026-10-30):** implementation is yours: commit, push
and open PRs as the user, with plain `git` and `gh`. Every review, label, comment
on someone else's PR and merge is the Reliant bot's (`reliant-labs[bot]`):
run it through `reliant github gh --repo <owner/name> -- <gh args>`, or take a
one-hour token scoped to that repository from `reliant github token --as app
--repo <owner/name>`. Never review, label or merge as the owner's account
(`reliant-01`): its ruleset bypass is the owner's alone. Fall back to the user
only where the bot cannot act at all, and say so.

**Never merge a PR yourself: no `gh pr merge`, `--auto` included, no `--admin`, and no
label.** Open the PR **non-draft** when it is ready (a draft is never
reviewed), report its URL and stop. On `review:changes` the workflow's fixer
fixes and pushes; every push is checked and reviewed again. `hold` keeps a PR out of
the pipeline, `needs:human` hands it to the owner as an inbox question. Design: control-plane
`docs/pr-pipeline.md`. `scripts/fastlane.sh` (control-plane) is the owner's emergency path, not a
way to skip the pipeline.

**Releases are control-plane's `rc-train` workflow's, never a chat's.** It cuts
a release candidate hourly from green mains, or right after a PR
labelled **`release:asap`** merges (add that label to ship sooner; it counts only
from the bot or the owner), holds new cuts until the previous set is promoted, and merges
reliant's own `chore: release` version-bump PR itself.

## Forge: always the newest

Bump to the newest forge, never a chosen older one: reliant dogfoods both forge
and its upgrade process. (A forge PR head ahead of its merge is allowed, then
re-pinned to forge's `main` before merging: `dev-docs/pinning.md`.) Follow `dev-docs/forge-upgrade.md`, and record the bump
in its upgrade log in the same PR.

## Load these skills before touching their area

- `web-styling` — any styling/layout change under `frontends/web/src` (semantic tokens, the `bg-muted` elevation trap).
- `onboarding-flow` — onboarding, or anything that creates a daemon during it (a background effect can complete onboarding with no user action).
- `oauth-provider-login` — Claude/Codex provider OAuth (Electron daemon callback vs `reliant auth serve`).

## Testing while iterating

Run the affected tier first: it runs ONLY the tests your diff can reach (Go
packages plus their reverse dependencies, `-short`; the vitest files importing a
changed web module; electron when it or a file it reads changed) and says why each ran:

```bash
task test:affected                          # diff vs merge-base with origin/main, all lanes
task test:affected:plan                     # same decision, nothing run
task test:affected LANES=go                 # one lane; TEST_BASE=<rev> moves the base, TEST_FULL=1 runs all
task test:short -- ./internal/<pkg>/...     # one package by hand: -short, cached, no -race
task ci:merge                               # the merge gate (local; the PR check reuses its phases)
```

`go.mod`, `package.json`, `Taskfile.yml`, config, or a path nothing claims runs the whole
lane. A migration also runs the DB-backed packages it reaches. Rule table and
blind spots: `dev-docs/testing-affected.md`.
Never run the unscoped `npx vitest` for a quick check: ~750 files, minutes under load.

- **Use `task`; there is no Makefile.** Nothing here stops another agent's
  environment. For the full lane of one package run
  `task test -- ./internal/<pkg>/...` (no `-short`, `-race`) once at the end;
  never the unscoped `task test` as a quick check (the whole module, web and
  electron).
- **Two gate tiers.** The merge gate (and the `pr` workflow's check, which reuses its phases) runs only what the diff
  reaches, `-short`: direct importers, plus the transitive ones when they add at
  most 20 packages, and it compiles every test package. The release gate on main runs
  everything in full: `-race`, every slow test, integration, e2e. So a slow
  test, or a package two imports away from a hub you changed, runs only there: when
  you touch code one covers, run its package with `task test -- ./<pkg>/...`.
  New and changed tests run 3x in `task test:flake` (run it yourself for a new test; the PR
  check records the changed packages' tests for flake scoring). A red main opens a
  `main-red: reliant` issue in control-plane that stops the line until it is fixed or reverted
  (`gate-health.yml` also keeps a `ci:main-red` issue here). Details:
  `dev-docs/merge-and-release-gates.md`.
- **Flaky = delete immediately; rewrite as a new deterministic test if it's
  worth having** (owner, 2026-11-01: "a flaky test is a broken test, and is
  less useful than if we just deleted that test"). An existing test that fails
  intermittently is deleted, not root-caused (the test, or just its flaky
  assertion), in the same PR that finds it, with an issue labelled
  `flake:removed` holding the test body and the failure signature. A failure caused by the
  host (inotify or fd budget exhausted, disk full) makes the test `t.Skip` with
  a message naming the missing resource, never fail. Never re-run to green: the
  `Flake report` workflow on main reruns failed tests once and files a
  `flake:suspected` issue for each that then passes, without turning anything red.
- **DB-backed tests need no database from you.** They use forge pgtest's
  shared embedded Postgres (the major `forge.yaml` declares, booted on first
  use and shared by every test process on the machine; each test gets its own
  copy of a migrated template), or `FORGE_TEST_POSTGRES_URL` (a maintenance
  DSN on that major) when you point them at a server of your own. They **never
  read `DATABASE_URL`**, and they run under `-short` too.
- No `-count=1` or `-race` in the inner loop — they defeat the test cache,
  which is correct for hermetic tests. Never set a private `GOCACHE`.
- The cache only sees files the test process itself reads. A test that execs a
  child reading repo files (not embedded, not in `t.TempDir()`) must skip under
  `testing.Short()` or `os.ReadFile` those inputs itself.
- A new test that takes >2s: first make it fast — a fixed wait on a production
  timeout or backoff gets a package-level var or option the test shrinks. Only
  if it is inherently slow (a cluster, a real subprocess) does it call
  `testkit.Slow(t, "<why>")` first, which moves it off the merge gate into the
  release gate. Gate it, never weaken the assertion.
- Anything expected to run >~2 min: `run_in_background` + `shell_wait`.
- **Never start long work with `nohup`, a trailing `&`, `setsid` or `disown`.**
  Use `run_in_background`: the daemon then owns the command's whole process
  group, limits it, and `shell_kill` takes all of it down. What you detach
  yourself is invisible to the daemon and to every other agent. On 2026-10-30
  the shared machine ran out of processes (~5,200 bash) and was restarted,
  killing every agent's work; gates started with `nohup … &` were part of it.
