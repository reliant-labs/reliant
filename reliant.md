IMPORTANT: Reliant has launched and follows real semver, with the major locked at 1 (owner, 2026-11-05). Users and their daemons, Electron apps, SDKs and workflows run older releases than the server, so **a change must stay backwards compatible**. Never break a public surface within v1. The public surfaces are proto/RPCs, the CLI, config and workflow YAML, the DB schema, and the SDK (`sdk/go`, `sdk/ts`). The Go import API of `pkg/` is not one (owner, 2026-12-17): control-plane is its only importer outside this module, so a `pkg/` package may change incompatibly in a minor with no deprecation shim, and whoever bumps control-plane's reliant pin fixes its importers. Code no other module imports goes in `internal/`. To replace something, add the new path beside the old one, mark the old one deprecated, and keep it working. It is removed only in a future major, which only the owner decides. A `feat` PR makes the next release a minor, and anything else makes it a patch. A `!` title or a `BREAKING CHANGE:` footer is refused at the release cut. The merge gate fails a `buf breaking` proto change, and a migration that declares `forge:breaks-rollback`, unless the owner accepted it with `breaking:approved` / `migration:breaks-rollback-approved`, applied by the owner or by the Reliant bot on the owner's instruction (owner, 2026-11-19); no other account's label counts.

Forge-compliance work follows the same v1 compatibility rules: retain compatibility paths while adopting native shapes. The approval labels above are gate exceptions, not permission to break v1 compatibility; never add them yourself. Server-declared minimum client versions and upgrade/reload notices do not make an incompatible change backwards compatible. Any proposal to remove a public compatibility path must wait for the owner's decision on a future major release, not a breaking window on v1.

IMPORTANT: **we always** need to recover gracefully, to allow conversations to continue.

## Engineering disposition

For anything hard to change later (architecture, public APIs, schemas, lifecycle), name the realistic alternatives, devil's-advocate your own pick, and choose the durable design over the quick fix. **Don't manufacture urgency**: there is almost never real time pressure, and user frustration usually means you haven't converged on the right thing; ask "is this correct?", not "is this faster?". Trivial work: just do it.

## Architecture

Reliant is a **multi-tenant distributed system** with three server roles — **API server**, **worker**, and **daemon gateway** (`reliant server api|worker|gateway`) — plus the **daemon**. There is no all-in-one server process.

- We use **NATS** to send messages to the tools daemon.
- The **API server**, **worker**, and **daemon gateway** do **not** have access to the user's filesystem. Only the **daemon** does.
- The server roles run no code and touch no repository contents (owner, 2026-11-27; `internal/architecture/server_roles_no_code_test.go`). The one exception, owner decision c669496f (2026-12-15): **server-side GitHub writes, workflows only** — `github/ref.create` and `github/content.put` as a workflow's action step, in a run its activation launched `--acting-as app`, on the activation's repository, with the App's installation token for that one repository (`internal/integrations/httpaction/repo_write.go`). Agent chats keep writing through their daemons.
- The **daemon may not run on the same device as the user**, so do not assume local-device or same-machine access patterns outside the daemon boundary.

## Running reliant to build reliant

`forge env up dev` in this checkout runs the product alone (`deploy/kcl/dev/`): api, worker and gateway under air, the `frontends/web` Vite server, and forge host Postgres 16, NATS and Temporal; no control plane, no docker, no k3d. `forge env up dev` in `../control-plane` is the full platform (billing, LLM gateway, managed workspaces, Electron) and needs k3d. There might be 10 stacks running at a time, one per worktree, each on its own 100-port block with its own data: never assume a port. `./.reliant/tools/port-info.sh` (`--cp` for control-plane's) or `forge env config dev` prints them.

- Never kill or pkill reliant processes (you may be killing yourself); air and Vite hot-reload, so you never need to. `forge env down dev` stops only the stack of the checkout it runs in.
- You are often working in a worktree: keep edits in that worktree. When looking for a file, check both your worktree and the main git worktree.
- `task --list` names every task; each runs the forge `forge.yaml` pins, never whatever `forge` is on PATH (`scripts/forge.sh`: a forge at the pin, else `reliant forge`, else `go run`). Go tests that run forge take it from `forgetest.Pinned(t)`.

## Database (Postgres only)

- Migrations are forge migrations in `db/migrations/` (`<YYYYMMDDHHMMSS>_<name>.up.sql`, forward only, applied by forge's migrator). Create them with `task db:migration NAME=<name>` — never hand-write the version. Each one says whether the previous release survives it: `-- forge:backward-compatible — <why>` (the default; expand/contract) or `-- forge:breaks-rollback <why>`, enforced by `forge lint --migration-safety`. One file runs as one transaction; a `CREATE INDEX CONCURRENTLY` must be the only statement in its file (see `internal/db/SCHEMA.md`).
- The forge ORM projects the applied schema into `internal/store`: after a migration run `task generate:forge` (`task generate:check` fails if you forgot) and commit what it writes. Queries live in `internal/store/<entity>_repo_ext.go`, each taking forge's handle, `orm.Context`; there is no repository facade over them (the hand `*db.Repo` was deleted), so a consumer declares the store role it needs in its own package (rules: `internal/db/SCHEMA.md`). There is no sqlc.
- Key tables: `chats`, `messages`, `message_content_blocks` (text, tool calls), `workflows`, `projects`, `worktrees`.
- Each dev stack has its own reliant database, named by `forge env config dev`: this checkout's stack runs one on its port block; control-plane's is on its docker-compose Postgres, **localhost:5434**, holding real data — read-only, never drop or mutate it.

## Logs

Every log — backend, browser console, Electron — is under `.forge/logs/dev/` of the checkout that ran `forge env up dev`: `./.forge/logs/dev/` for this checkout's stack, `../control-plane/.forge/logs/dev/` for control-plane's (`reliant-temporal-worker.log` = tool execution / call_llm / spawns, `reliant-api-server.log` = RPC handlers, `frontend_web.log` / `frontend_reliant-web.log` = UI `[browser:<level>]` lines). Never add another log location. Load the `dev-logs` skill before debugging: full file map, DB queries, and how to prove a sink is live before trusting a zero-hit grep. `./.reliant/tools/log-search.sh` greps them.

## Landing a PR

Shared rules (open the PR non-draft with `../control-plane/scripts/pr-open.sh`, which runs the preflight first, and stop; never merge/label/release, GitHub identity as the bot, flaky = delete, `run_in_background` never `nohup`) are in the project root `reliant.md`. reliant's PR is landed by control-plane's `pr` workflow (`scripts/pr/check.sh` on the head merged onto main, review, fixer, bot squash-merge); `rc-train` releases, `release:asap` ships sooner. The full suite runs on main after the merge and gates the release. Detail, labels and the two local gates (`task ci:merge`, `task release:gate`): `dev-docs/merge-and-release-gates.md`. The preflight is required before every later push to an open PR too: `../control-plane/scripts/pr/preflight.sh` on the committed head.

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

Run the affected tier first: only the tests your diff can reach (Go packages and reverse deps `-short`, vitest files importing a changed web module, electron), each with why:

```bash
task test:affected                          # diff vs merge-base with origin/main
task test:affected:plan                     # same decision, nothing run
task test:affected LANES=go                 # one lane; TEST_BASE=<rev> moves the base, TEST_FULL=1 runs all
task test:short -- ./internal/<pkg>/...     # one package: cached, no -race
task ci:merge                               # the local merge gate
```

Unscopable paths (`go.mod`, `package.json`, config) run the whole lane; rules and blind spots: `dev-docs/testing-affected.md`. Never the unscoped `npx vitest` as a quick check (~750 files).

- **Use `task`; there is no Makefile.** For one package's full lane run `task test -- ./internal/<pkg>/...` (no `-short`, `-race`) once at the end; never the unscoped `task test` as a quick check.
- The merge gate and the PR check run only what the diff reaches, `-short`; slow tests, `-race`, integration and e2e run only in the release gate on main. When you touch code a slow test covers, run its package with `task test`. Run `task test:flake` for a new test.
- **DB-backed tests need no database from you** (forge pgtest's shared embedded Postgres, or `FORGE_TEST_POSTGRES_URL`); they never read `DATABASE_URL`.
- A new test over 2s: first make it fast (shrink a production timeout through a package-level var or option); only an inherently slow one calls `testkit.Slow(t, "<why>")`. A test that execs a child reading repo files skips under `testing.Short()` or reads those inputs itself.

The rest (tiers, flake tooling, cache rules): `dev-docs/merge-and-release-gates.md`, "In brief: landing a PR and testing rules".
