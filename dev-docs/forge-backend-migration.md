# Backend/tooling Forge equivalence ledger

## Baseline and scope

Audited 2026-11-08 after fetching and fast-forwarding clean worktrees to
Reliant `fb63f15dd` and control-plane `41f9c70a0`. This supersedes the **state
claims**, not the design history, in `research/forge-migration/`.

The target is scaffold-equivalent infrastructure and extension seams, not
replacing product workflows with generic CRUD or making every file's name
match a newly scaffolded app. Reliant is a launched v1 product: CLI commands,
RPCs, configuration, daemon protocol and persisted workflows remain compatible.

Parallel ownership: control-plane ORM migration (including #2048), frontend,
serialization analyzer, and pipeline re-review are **not this slice**. Do not
reopen the work already merged in control-plane #2036/#2037/#2039 or Reliant
#2273/#2276/#2277. Those removals, implementations and error conversions are
present on the audited main commits.

### Method and limits

Read each project's **pinned** `architecture`, `services`, `api`, `testing`,
`dev`, `deploy` skills and `project capabilities` / `project libraries`.
Pins: Reliant `v1.2.1-0.20261108035756-6d8c0ab6008f`; control-plane
`v1.2.1-0.20261108014235-88cb28c2f5ab`. The six skill bodies were identical.
`project libraries lifecyclekit observe` confirms the supervision/telemetry
extension APIs; no replacement framework is needed.

Ran `reliant forge project audit --json` in each checkout, then checked source
behind material findings. This is static inspection, **not** a full lint,
generation-convergence proof, live dev/deploy exercise, production telemetry
freshness check or exhaustive authorization review. No full gates or deploys
were run. Audit can regenerate the descriptor; both working trees stayed clean
after it. On this run stdout had a buf-resolution line before its JSON (reported
as Forge defect `cb2a3cb7-4c6a-4c16-8d3d-91b1ec63ff40`); do not consume that
capture as pristine JSON or interpret failure to parse as an app finding.

## Already equivalent — retain, do not rebuild

| Concern | Verified evidence / boundary |
| --- | --- |
| Handler shape and Deps | `internal/handlers/project/service.go` has `Deps`, constructor validation, a pb-through `*Service`, generated unimplemented embedding and registration. Consumer-owned repository roles live in `deps.go`. Optional collaborators are explicitly marked. Audit finds implementations for every managed RPC, no orphan stub services, no CRUD-shape stubs and no scaffold TODO markers (37 services). Presence is not proof of business correctness. |
| Composition | `internal/app/roots_{api,worker,gateway}.go`, owned `compose.go`/provider files and generated `graph_gen.go`/`routes_gen.go` already use Forge roots. `cmd/reliant/cmd/serve.go` is the owned process policy; `roots_gen.go` preserves `server api`, `server worker`, `server gateway`. `roots_api_test.go` and neighboring root tests pin routing, reach and stop ordering. No migration back to `Infra` is appropriate here. |
| Errors | Both handler Connect-error and per-handler error-mapper rules are enforced at error in `forge.yaml`. `internal/grpc/user_chain.go` uses `serverkit.NewChain`, which installs `svcerr.Interceptor` innermost. Unknown causes are redacted by the library, not exposed as raw driver text. #2276/#2277 already replaced the historical patterns. |
| Authentication | `internal/grpc/user_chain.go` requires an auth interceptor, wraps it as the user audience and feeds generated `middleware.UnauthenticatedProcedures` into `NewUserAuth`. Product JWT/API-key/`rlat_` resolution and caller context are app seams, not missing Forge auth. `internal/handlers/project/rpc_create_project.go` resolves `auth.MustGetUserID`; project methods pass caller IDs into repository operations. Daemon listener authentication is separate, intentionally. |
| Generated ownership | Audit: 570 certified files, zero modified/missing/orphan files; one declared disowned frontend hook barrel (frontend owner). `gen/`, stores, graph/routes, config and mocks remain generated. Do not hand-edit them. A descriptor being current is narrower than all generators converging. |
| Config/codegen | `proto/reliant/config/v1`, generated `internal/config`, `config.LoadReach` and `serverkitConfig` supply per-role typed config and process validation. Audit finds no scalar Deps config findings. `forge.yaml` explicitly declares non-Forge generators as ordered `generate.hooks` with write sets (tools, schemas, integrations, etc.); these are valid extension seams, not dead sqlc. |
| Database | `forge.yaml` projects applied migrations into `internal/store`; `internal/db` was then the app repository facade (`*db.Repo`, since deleted: callers now take forge's `orm.Context` and declare their own store roles). #2273 removed dead statement-executor/sqlc leftovers. Custom SQL in owned `*_repo_ext.go` is a supported Forge path, not a migration failure. |
| Dev/deploy | `deploy/kcl/workloads.k` declares builds, commands, probes, resources and migration job once; `dev/main.k` binds the standalone product stack (the public demo is the production build in fixture mode, control-plane prod's `reliant-preview`, `dev-docs/preview-env.md`). Three product roles are deliberate. control-plane imports sibling workloads at its pin, rather than Reliant inventing a second platform prod environment. `.air.{api,worker,gateway}.toml` provide hot reload. See `dev-docs/preview-env.md` and control-plane `deploy/kcl/workloads.k` sibling section. |
| Tests | `Taskfile.yml` offers scoped cached `test:short`, affected selection, full package, integration and e2e lanes; `sdk/go` is its own module with explicit test tasks. Generated handler helpers/mocks coexist with real product tests. `testkit`/shared Postgres and slow-test marking are the paved path. No need to convert every meaningful hand-written assertion into a scaffold row. |
| Production telemetry | `internal/observability/observability.go` delegates SDK setup to Forge `observe.Setup`; the process installs it before constructing clients and flushes after supervision. `user_chain.go` supplies RPC trace/log/metrics/recovery/request-id layers with product classification; NATS/Temporal propagation remains in `internal/observability/{propagation,temporal}.go`. Product metrics and Prometheus registry are necessary additions, not a second OTLP stack. This verifies wiring, not delivery from live prod. |

## Codemods reviewed 2026-12-30

The codemods a forge v1.62.0 dry run still listed, each run with the pinned
forge.

| Codemod | Result |
| --- | --- |
| `observe-chain-logger` | Applied to 28 packages. Eleven have a `Deps.Logger` their generated decorator binds: `daemonmirror`, `egresslimit`, `integrations/inputoptions`, `llmusage`, `orgmove`, `planning`, `privacy`, `providerbackoff`, `seatmatch`, `triggerowner`, `workflowdrafts`. In production that logger is `slog.Default()` too (`g.Log`, or passed directly, or left nil), so their log lines do not change; a test that passes its own logger now gets the calls. The other 17 bind none and still log to `slog.Default()`: `accesstokenclient`, `chatprlinks`, `cliauth`, `controlplane`, `credentials/{automationtokens,connectionvault,orgaccounts,provideraccounts}`, `dockerengine`, `forgecred`, `gitcredentialclient`, `integrations/{ghblobs,ghusers}`, `llm/accountrouter`, `localprobe`, `mergequeue/ghrest`, `messagewrite`. |
| `cmd-server-config` | Not applicable. It adds `ServerConfig(cfg)` calling `serverkitConfig(cfg, rootConfigs{})`, and reliant's `serverkitConfig` reads the health address from the role's command config in `rootConfigs`, so the added function would always return an error. The `server_*_role_test.go` tests call `serverkitConfig` with real role configs. |
| `connect-errors` | Nothing to rewrite. Two sites have a computed code and stay: `internal/controlplane/coverage_blob.go` relays the code control-plane answered, which its caller tells PermissionDenied and NotFound apart by; `internal/readguard/readguard.go` (`copyError`) copies an existing Connect error, metadata and details included, for another caller. |
| `tests-capture` | `task test`, `test:integration` and `test:e2e` already record their lanes through `scripts/test-capture.sh`. The CI report step it also names is not added: CI is moving off GitHub Actions. |
| `native-public-auth-gate` | Not applicable: the mobile app signs in. |

## First bounded fix in this slice

`runRoot` initialized telemetry before schema migration, but handed its only
flush callback to the root supervisor **after** migration. A migration error
returned without flushing; a failure before supervision could likewise bypass
it. The process now immediately defers the **same once-only callback** it passes
to supervision. Running roots still flush after their nodes stop; early failures
also flush; shutdown retains the Provider's independent 10-second context rather
than using the canceled process context. No command, config, wire or schema
changes. `serve_telemetry_test.go` tests the two cleanup paths, error retention,
and the owned wiring's registration order without starting an exporter or DB.

## Prioritized remaining slices

1. **Control-plane startup composition/lifetime (design required).** It still
   uses `Infra`/`NewComponents`/`ServeSpec`, not generated roots. Its serve path
   constructs infra/components before `serverkit.Run` starts telemetry. A
   candidate must map all commands, optional clients, shared-state ownership,
   session-backed leases and failure cleanup before converting. See the sibling
   checklist `control-plane/docs/forge-backend-migration.md`. Do not run a broad
   codemod and assume behavioral equivalence.
2. **Control-plane typed Deps and optional contracts.** Audit reports 174 scalar
   Deps fields across 72 packages and 145 optional-dep dereference findings across
   25 packages. These are triage lists, **not 319 proven defects**. Start one
   package at a time: separate real configuration from instance identity/runtime
   data; prove constructor invariants and deployed variants before making a
   collaborator required or adding a guard. Never silently return success from
   an operation missing its required collaborator. Coordinate with ORM owner.
3. **Reliant user-chain policy parity (owner decision).** `user_chain.go`
   deliberately selects `NoValidate`, `NoAudit`, and unbounded Connect payloads
   (`ReadMaxBytes`/`SendMaxBytes = -1`). Thus it is not fully default-policy
   equivalent even though it uses the scaffold mechanism. Enabling proto rules
   or Forge's default cap can reject existing v1 clients and attachment/file
   flows. Auditing needs a principal adapter plus retention/privacy/delivery
   decisions, not Forge's default anonymous principal. Inventory real methods,
   payloads and validation rules, then propose a compatible rollout with tests.
4. **Authorization analyzer integration, not blind auth rewrites.** Reliant's
   audit warns all 331 authenticated methods lack `middleware.GetUser`; it does
   not recognize `auth.MustGetUserID`. control-plane's eight owner-scoped errors
   include `deploy.callerOrgID` and an app-wired secret access authorizer; source
   proves these resolve callers and scope org IDs. Check each call path and
   negative tests before marking resolvers or documenting genuinely global RPCs.
   No blanket suppression, no finding count presented as a tenant escape.
5. **Test/telemetry closure evidence.** Scoped tests accompany each migration;
   live collector continuity, startup failure diagnostics, shutdown flush, NATS
   and Temporal parent propagation need targeted runtime proofs when those
   boundaries change. Static generated-file certification cannot prove these.
   Full release gates remain the designated pipeline operator's work.

### Necessary app-specific seams — not backlog

- CLI and daemon own user filesystem access; API/worker/gateway do not. Keep the
  daemon/NATS routing and retry/recovery contract; no generic CRUD on workflows,
  tool execution, chat recovery, billing or deploy orchestration.
- Temporal workers, workflow/activity semantics and domain-specific long-lived
  stream drains remain owned components under Forge supervision.
- Per-audience auth, machine wake, RPC deadline exceptions, product error classes,
  update feeds, proxy routes, platform K8s operators, and SQL query extension
  seams are intentional. Reduce duplicate infrastructure, not product semantics.
- Release-train/re-review machinery is owned elsewhere; no changes here.

### Missing Forge capability / tooling friction

No missing primitive was established for lifecycle, middleware, typed config,
ORM extension SQL, multi-root binaries, telemetry, or declarative deploy. Forge
already has `fix composition-graph`, `fix narrow-deps`, `fix connect-errors`,
`--config-deps`, `--optional-deps-guard`, `--tracing`, `--graph` and explicit
caller-resolver markers. Applicability is not permission to mass-rewrite.
The audit JSON stdout contamination above is a genuine tool defect, reported
rather than normalized into project tooling. Historical audit prose is not
proof that Forge lacks a capability today.

## Scaffold differences, reviewed 2026-12-30

Compared with a project created by forge v1.62.0 (one service, one Next.js
frontend). "Keep" is a deliberate difference; "adopt" is worth doing and says
what is left. The declines are recorded with `forge project disown --absent`.

| Scaffold has | reliant | Decision |
| --- | --- | --- |
| connect-go v2 (`connectrpc.com/connect/v2`) | connect v1: 788 hand-written non-test Go files import it, most of them under `internal/handlers` | **Adopt, scheduled last (owner, 2026-12-30)**: after control-plane's processes run on composition-graph roots, reliant first. forge allows one major per project, so the generated code changes in one step. Two things need care: v2 reads at most 4 MiB per message by default where reliant sets no limit, and the published Go SDK is on v1 (`sdk/go`, whose `Error.Code` is a v1 `connect.Code`), a public surface that must keep compiling. |
| `gen/` as its own module, joined by a `replace` and `go.work` | `gen/` is part of the root module | **Keep.** `go install …/cmd/reliant@<version>` refuses a module whose go.mod has a `replace`. The one reliant has, for `sdk/go`, already needs `scripts/sdk-release-pin.sh` at every release. control-plane also imports `gen/reliant/...`. |
| `internal/app/auth.go`, `internal/middleware/middleware.go` | `internal/auth`, the `NewUserAuth` provider, `internal/middleware/claims.go` | **Keep** (`auth.go` declined). Authentication is a product seam: JWTs, API keys and `rlat_` tokens, per audience. |
| `cmd/<bin>/cmd/metrics.go`, `internal/metrics` | metrics declared in `internal/observability` and the packages that own them | **Keep** (declined). They add a `reliant metrics` command to a CLI surface pinned by tests. |
| `cmd/<bin>/cmd/commands.go` and `usercmd` | `preview-url`, `providers`, `integrations`, `project`, `worktree`, `chat`, `machine`, `preview`, `models`, `mcp`, `task`, `trigger` and `wait` in `cmd/reliant/usercmd`, every other command in `cmd/reliant/cmd` | **Adopted where it makes the tests lighter**, below. Command names, flags and exit codes stay. |
| Listeners, chain and auth in `internal/app/providers.go`; interceptors in `internal/middleware` | `internal/grpc`: 3,176 non-test lines in 21 files, and its `interceptors` package | **Adopt in four moves**, below: two before connect v2, two with or after it. |
| Generated config in `internal/config` | generated `internal/config`; the hand-written product config is `internal/projectconfig` | **Adopted.** `pkg/config` re-exports `Roots` and `RootNamed`, which three of control-plane's tests call. |
| `deploy/kcl/{staging,prod}`, `base/env.k`, ingress, k3d files | `dev`, `desktop`, `preview`, `release` | **Keep.** control-plane deploys reliant's workloads. |
| `docker-compose.yml`, OTel collector files, `secrets/dev.yaml` | host Postgres, NATS and Temporal from forge | **Keep** (compose and collector files declined). The dev stack runs no containers. |
| `.gitattributes` | forge's merge rules only | **Adopted, merge rules only (owner, 2026-12-31).** `/AGENTS.md` (hand-written Project Notes) and three hand-written files that match by name are left out. No `* text=auto eol=lf`: it would normalize three test fixtures that hold CRLF on purpose (`miami.ics`, two OpenRouter wire captures). |
| `.githooks/commit-msg`, `.githooks/pre-push`, `.pre-commit-config.yaml` | `.githooks/pre-commit` with its own guards | **Keep.** PRs are squash-merged and the preflight checks each pushed head, so both hooks would repeat work or check text that is not kept. |
| GitHub workflows `deploy`, `e2e`, `proto-breaking` | merge and release gates, `scripts/check-compat.sh`, control-plane's `rc-train` | **Keep** (declined). CI is moving off GitHub Actions. |
| `.github/workflows/pgo-refresh.yml` | control-plane's `pgo-refresh` workflow opens the PR that refreshes `cmd/reliant/default.pgo` (last #5388) | **Keep** (declined). |
| `.github/dependabot.yml`, `CODEOWNERS` | a hand-written `.github/dependabot.yml`, no `CODEOWNERS` | **Dependabot adopted (owner, 2026-12-31)**: monthly, minor and patch grouped, majors and hand-moved pins left out (the file says which). **`CODEOWNERS` open.** No decision was found. |
| `tools/tools.go` | `tool` directives in go.mod | **Keep.** Go's own replacement for the file. |
| `benchmarks/` | Go benchmarks beside the code they measure, run by `task bench` | **Keep.** |
| `pkg/app/CONVENTIONS.md` | no `pkg/app` | **Keep.** It explains a package reliant does not have; `internal/app/doc.go` is the equivalent place. |
| READMEs in `db/`, `db/seeds/`, `proto/api/`, `examples/`; `scripts/bootstrap.sh`; editor and devcontainer files; `CHANGELOG.md` | `internal/db/SCHEMA.md`, `CONTRIBUTING.md`, `docs/changelog.mdx`, `.reliant/mcp.json` | **Keep.** |
| Linters `funlen`, `gocognit`, `gocritic`, `interfacebloat`, `nestif`, `noctx` | not enabled | **Open.** Their findings here have not been counted. |
| 242 scaffolded test files, five `*_repo_ext.go`, `deploy/kcl/demo` | absent | **Keep.** The tests are one-time stubs, the stores' tables were dropped, and the demo env was retired (#4110). |

`internal/grpc`, each move its own PR, no route or status changing. connect v2
replaces interceptor types and the chain builder, so the files that use them
move with it and are not rewritten twice:

1. **Done:** the 12 handlers control-plane calls with the internal-service
   secret are `internal/controlplaneroutes`. They are plain `net/http` and
   import no connect package.
2. **Done:** `activity_principal.go` and `membership.go` are in
   `internal/middleware`. Neither imports connect.
3. **With v2:** `client_version.go`, `forge_api_disabled.go` and the
   `internal/grpc/interceptors` package to `internal/middleware`, and
   `user_chain.go` and `daemon_listener.go` beside their providers in
   `internal/app`.
4. **After 3:** what is left (`api_listener.go`, `server.go`,
   `stream_compression.go`) to `internal/app`, or a package named for them if
   `internal/app` grows too large.

`usercmd` exists so that a command's tests build without the server. On
2026-12-31 `go list -deps -test` counted 2,923 packages in the test binary of
`cmd/reliant/cmd` and 627 in that of `cmd/reliant/usercmd` with `preview-url`
alone (measured). What each family does to that number decides whether it moves:

- **Moved:** `providers`, `integrations`, `project`, `worktree`, `chat`, `machine`,
  `preview`, `models`, `mcp`, `trigger` and `wait`. With all of them, and `task`,
  which was written there, the test binary of `usercmd` links 987 packages
  (measured the same way on 2027-01-02; that of `cmd` links 2,935). `trigger`
  reads a stored trigger's definition through `internal/triggers/triggerspec`:
  `internal/triggers` itself would add about 490 packages.
- **Keep in `cmd`: `workflow`.** Moving it would add about 520 packages to the
  test binary of `usercmd`, so to the tests of every other command there
  (measured). They come mainly from the scenario runner
  (`internal/workflow/scenario/runner`, about 510 by itself). `internal/launch`
  and `internal/llm/tools`, which it also imports, bring most of the same
  packages, so no single small move takes them out. What `workflow run` shares
  with `trigger`, it takes from `usercmd`.
- **Keep in `cmd`:** `secret`, `auth` and `daemon`. Each imports
  `internal/toolexec/daemonruntime`, which links 2,585 packages by itself
  (measured), so moving one would undo nearly all of the gain. `db` imports
  `internal/app`.
- **Keep while they use the helpers of a kept family:** `github` and `forge`
  use `auth`'s, and `pipeline` uses `github`'s.
- **Keep in `cmd`:** `version`. forge scaffolds it there, and `root.go` prints the
  same text for `reliant --version`.
- **Last, if at all:** `storage` and `update`, which read config loaders and
  `verbose` from `root.go`.

What a command needs to reach a server (which server and login, the HTTP and SDK
clients, the refusal of an old CLI) is in `cmd/reliant/cliconn`, which commands in
`cmd` and `usercmd` share. Their tests share `cliconn/cliconntest`, which keeps them
off the machine's real login.

`TestUserCommandsDoNotLinkTheServerGraph` fails when `usercmd` or `cliconn`
reaches `internal/app`, `cmd/reliant/cmd`, `daemonruntime` or `internal/triggers`.

The `usercmd` moves do not depend on v2 and can go at any time.

## Decisions needed before broader implementation

- **CP roots:** decided. The owner approved moving control-plane onto Forge roots
  incrementally, preserving process boundaries, commands and shutdown order.
- **Reliant policy:** retain v1-compatible behavior while adding per-method
  bounds/validation and a principal-aware audit rollout (recommended), versus a
  global default switch that risks breaking existing clients. Decide the product
  payload and audit/privacy contract first; a migration assignment is not approval.

## Maintenance / acceptance

For each slice record exact base, changed owned inputs, intentional seams and
scoped build/test commands in its PR. Generate only when inputs require it and
commit generated results; never patch generated output. Re-fetch main before
claiming a remaining item. Keep this ledger and the CP checklist linked; remove
resolved candidates with the landing PR reference. No whole gates, queue labels,
merge commands or polling are part of an author slice.
