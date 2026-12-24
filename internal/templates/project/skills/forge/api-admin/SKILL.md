---
name: api-admin
description: Offer your app's rpcs as admin actions (refund an order, reset a user's MFA, replay an event) with `(forge.v1.method).admin` and per-field `(forge.v1.admin_field)` — roles, row subject, result-list row subjects (`row_subject`), typed confirmation, required reason, impersonation, dry run and bulk limits; what `forge generate` writes (gen/forge_admin_actions/, AdminProcedures in procedures_gen.go, internal/app/admin_listener.go); the internal admin listener that serves actions to operator tokens and the public listener's 404 for admin-only rpcs; the six warn-first lint rules; `forge.processes.yaml` for a project with no `//forge:root`; `forge admin list|call|runs|approve|decline` (hosted envs through the control plane, cluster envs over a port-forward). What runs actions: the control plane's AdminActionsService (it calls hosted envs itself), `forge admin call` (port-forwards to cluster envs) and reliant's console Actions area (off by default, `ADMIN_ACTIONS_UI`); until the control plane delivers operator keys and advertises admin actions, every run is refused `admin_keys_unavailable` and `forge env deploy` refuses an env enabling them.
---

# Admin actions from your rpcs

An admin action is an rpc an operator runs against a deployed env: refund an
order, reset a user's second factor, replay a stuck event. You declare which
rpcs are actions, and for whom, in the proto, next to the rpc. Nothing is an
action until an rpc says so, and there is no service-wide switch: each action
is its own decision.

## What works today, and what does not yet

The app half is shipped; the control plane's half is mounted but cannot run an action yet:

| Piece | State |
|---|---|
| `(forge.v1.method).admin`, `(forge.v1.admin_field)` | shipped: parsed, validated, linted |
| `gen/forge_admin_actions/<service>.json` (the manifest) | shipped: written by `forge generate` |
| `AdminProcedures` / `AdminOnlyProcedures` in `procedures_gen.go` | shipped |
| **admin-only rpcs answer 404 on the public listener** | shipped: enforced at runtime, in every env |
| the app's internal admin listener (`internal/app/admin_listener.go`, port `forge-admin`) | shipped: serves actions to verified operator tokens only |
| the per-env `forge.AdminActions` switch and its render (port, env, keys Secret, NetworkPolicy) on the workloads whose process serves an action | shipped: `forge skill load deploy/admin-actions` |
| each env's release shape records every action's manifest entry and the one workload serving it | shipped: refused at projection when an enabled action has no single serving workload |
| the control plane's AdminActionsService, which authorizes, audits, mints tokens and calls hosted envs | mounted, but operator keys are not delivered yet: every run is refused `admin_keys_unavailable`, and it does not advertise admin actions, so `forge env deploy` refuses an env enabling them |
| `forge admin list/call/runs/approve/decline` (below) | shipped in the CLI; a run exits 2 (keys not delivered) until the control plane delivers keys, and exit 2 "this control plane does not serve admin actions yet" against one without the service |
| reliant's console Actions area (list, form, confirm, approvals, runs) | shipped behind the web config's `ADMIN_ACTIONS_UI = "true"`, off in every deployment |
| workflow steps | not shipped |

So today no operator can complete a run, but **declaring `admin` already
changes who can call the rpc**: an admin-only rpc (no `user_callable`) is no
longer served to end users. Every listener but the admin one answers 404 for
it — Connect, gRPC, a REST URL and an MCP tool alike — and lists no MCP tool for
it. Mark `user_callable: true` on an action your app's own users also call.

## The admin listener

`forge generate` scaffolds `internal/app/admin_listener.go` (yours) the first
time an rpc declares `admin`; the default root runs its `AdminListener` beside
the API listener (a `//forge:root` of your own needs an `AdminListener`
field). It is `serverkit.NewAdminListener` over the API listener's route set:

- it binds only when the env enables admin actions (the render sets
  `FORGE_ADMIN_ADDR`), and `FORGE_ADMIN_ACTIONS_DISABLED=true` turns it off in
  a running env; with neither, nothing binds;
- it serves the routes' admin actions and nothing else (any other path is 404),
  each call guarded by a single-use operator token bound to the procedure, the
  exact body and the pod (`forge skill load auth/operator-tokens`);
- its chain is the user chain's with the auth slot replaced by the operator's
  (`serverkit.AudienceOperator`); `debug_redact` and `admin_field.redact`
  response fields are cleared;
- keys that are absent or more than 7 days old never fail boot: the listener
  answers `Unavailable` (`admin_keys_stale`) until the control plane delivers
  fresh ones, and the public listener is unaffected.

In the handler, `middleware.GetOperator(ctx)` names the operator,
`middleware.GetUser` returns no user (unless the action impersonates one), and
`adminaction.IsDryRun(ctx)` says whether to change nothing. A project
scaffolded before `GetOperator` existed gets it from `forge fix
middleware-get-operator` (`forge project upgrade` runs it).

### A hand-composed root (`serverkit.Run`)

A project whose `serve.go` composes a `serverkit.Server` itself gets no
scaffolded `admin_listener.go`: build the listener with
`serverkit.NewAdminListener` over the same mount as the API listener and hand
it to `Server.AdminListener`. A nil result (no `FORGE_ADMIN_ADDR`, the kill
switch, or no mounted admin action) is assigned as is and binds nothing.

```go
admin, err := serverkit.NewAdminListener(serverkit.AdminListenerDeps{
    Config:   serverkit.AdminConfigFromEnv(),
    Listener: skCfg.Listener(),
    Routes:   routes, // the API listener's mount, as serverkit.Routes
    Chain:    serverkit.ChainDeps{Logger: logger, ReadMaxBytes: skCfg.ReadMaxBytes, SendMaxBytes: skCfg.SendMaxBytes},
    Logger:   logger,
})
if err != nil {
    return err
}
srv.AdminListener = admin
```

`serverkit.Run` binds it with the API listener (a bind failure fails boot)
and, on shutdown, drains both together inside `SHUTDOWN_TIMEOUT`: the admin
address stops accepting, in-flight admin calls finish, and only then do
workers stop and `OnShutdown` close the DB. Never run it as a
`serverkit.Worker` — a worker's context ends after the API drain, with no
shutdown budget, while every other worker stops. A root on
`lifecyclekit.Supervise` passes a non-nil one as `lifecyclekit.Component("admin", admin)`:
the same `Run`/`Drain`/`Close` either way (`services/shutdown`).

## Which process serves an action

An env's release records, for each action, the one workload that serves it,
and only that workload gets the admin listener's port. forge finds it by
joining the manifest with the project's processes and their services:

- **A project with `//forge:root` processes** (every scaffolded project):
  `forge generate` derives them into `gen/forge_service_catalog.json` — each
  root by the command path that runs it (`server`, `server api`), with the
  services its route sets serve. Nothing to declare.
- **A project that composes its servers by hand** (no `//forge:root`, so no
  catalog) declares them in a committed `forge.processes.yaml` beside
  `forge.yaml` (never in a `forge/` directory: KCL would take it for its
  `forge` module):

  ```yaml
  # forge.processes.yaml: the processes of the module's binary (forge.yaml
  # name) that serve admin actions, by the command path a workload runs them
  # with (its args), and the proto services each serves, fully qualified.
  processes:
    - command: [admin-api]
      services:
        - billing_admin.v1.BillingAdminService
        - user_admin.v1.UserAdminService
  ```

  It is decoded into the same catalog, so the render and the release shape
  treat a declared process exactly like a root: a workload serves an action
  when it is a forge-built `service` on a cluster or hosted runtime, runs the
  module's binary and has the entry's `command` as its `args`. Unknown keys,
  an entry with no `command` or no `services`, an unqualified service name
  and a command listed twice are refused (`forge env deploy`, a release cut).

If a project has both, **the roots win** and the file is ignored: the catalog
is derived from the code that runs, and a hand list beside it could only
drift from it. `forgeconv-admin-processes` (below) reports the ignored file,
so delete it once the project adopts `//forge:root`. Declaring processes is
the bridge for a project that has not; adopting roots is the long-term shape.

## Run actions from the CLI: `forge admin`

```bash
forge admin list prod                     # what the running release offers; whether you may run each (--json: schemas too)
forge admin call prod OrderService.RefundOrder --json '{"orderId":"o-1"}' --reason "ISS-7: double charge"
forge admin runs prod --status pending_approval
forge admin approve prod <run-id> --reason "checked the ticket"   # or decline
```

- **The control plane decides**: the `admin:invoke` grant, one of the
  action's roles, the reason, the typed confirmation (`--confirm-env prod`,
  forced for `dangerous`), the rate, idempotency and approvals. It audits each
  run before the app sees it. forge refuses only what would waste a run (a
  missing reason or confirmation, an action you cannot invoke).
- **`<action>`** is the procedure, the id (`shop.v1.OrderService.RefundOrder`),
  `OrderService.RefundOrder`, or `RefundOrder` when unique. The body is the
  request as Connect JSON (`--json '{…}'`, `--json @file`, `--json -`, or
  `--file`; default `{}`), sent byte for byte: the token binds its SHA-256.
- **Hosted env:** the control plane calls the app and returns the response.
  **Any other env** (a connected or self-managed cluster) is reached by forge:
  it picks a ready pod behind the workload's Service port `forge-admin` (the
  cluster and namespace come from this checkout's KCL), the control plane mints
  a single-use token bound to that pod (`MintOperatorToken`), forge
  port-forwards with your kube context (`pods/portforward`, `endpointslices`),
  calls it, and reports the outcome (`ReportAdminActionResult`; an unreported
  run shows `UNREPORTED`). The token is never printed.
- **Approvals:** a run that needs them exits 4 with its id and idempotency
  key; another operator runs `forge admin approve`. On a hosted env the
  control plane then runs it; on a port-forward env re-run the same command
  with the same body and `--idempotency-key`. `--wait` does either for you.
- **A person's act:** `call`, `approve` and `decline` are refused under CI
  and with a CI identity's credential (exit 9).
- **Exit codes:** 0 done; 1 refused or failed with the reason (policy, role,
  the app's error, declined); 2 could not tell (unreachable, signed out, rate
  limited, keys not delivered, no ready pod, outcome unknown, a control plane
  that does not serve admin actions yet); 4 waiting for approval; 9 needs a
  person. `list`/`runs`/`approve`/`decline` take `--json`; `call` takes
  `--json-out` (its `--json` is the request body). A failure with `--json`
  prints `{ok: false, error: {exit_code, code, reason, message}}`.

## Declare an action

```proto
service OrderService {
  // Refunds an order in full or in part and emails the customer a receipt.
  // Fails with FAILED_PRECONDITION when the order was never paid.
  rpc RefundOrder(RefundOrderRequest) returns (RefundOrderResponse) {
    option (forge.v1.method) = {
      admin: {
        roles: ["billing", "support"]   // who may run it (lower_snake)
        subject: "orders"               // offered on rows of this table
        confirm: ADMIN_CONFIRM_TYPED    // the operator types the env name
        idempotent: true                // runs carry an Idempotency-Key
        dry_run: true                   // the handler honours a dry run
        bulk_max_rows: 50               // one bulk run covers at most 50 rows
      }
    };
  }
}

message RefundOrderRequest {
  // The order to refund.
  string order_id = 1 [(forge.v1.admin_field) = {from_row: "id", hidden: true}];
  // The amount to refund in cents; zero refunds the order's total.
  int64 amount_cents = 2 [
    (buf.validate.field).int64.gte = 0,
    (forge.v1.admin_field) = {label: "Amount (cents)"}
  ];
}

message RefundOrderResponse {
  // The refund's id.
  string refund_id = 1;
  // The card refunded; operators never see it.
  string card_last4 = 2 [(forge.v1.admin_field) = {redact: true}];
}
```

The rpc's leading comment is the action's help text; each request field's
comment is its form help; `buf.validate` rules become form validation (the
app re-checks them on the wire, as for any caller).

### `(forge.v1.method).admin`

| Field | Meaning | Default |
|---|---|---|
| `label` | display name | the rpc name in sentence case (`Refund order`) |
| `roles` | operator roles that may run it, lower_snake; each env will declare who holds a role | none (only org owners) |
| `subject` | the table (as `db/migrations` creates it) whose data-browser rows offer the action | none |
| `confirm` | `ADMIN_CONFIRM_CLICK`, or `ADMIN_CONFIRM_TYPED` (type the env name) | click |
| `reason` | `ADMIN_REASON_REQUIRED`, or `ADMIN_REASON_OPTIONAL` for an rpc that does not mutate | required |
| `idempotent` | each run carries an `Idempotency-Key` header the handler may deduplicate on | false |
| `impersonate` | may run as one of the app's users (the operator stays the actor); the env must allow it too | false |
| `dangerous` | red in the console, typed confirmation forced, never bulk, never an agent tool | false |
| `user_callable` | also served to the app's own users; otherwise the public listener answers 404 | false |
| `dry_run` | the handler honours a dry run, so a bulk run can be dry-run first | false |
| `bulk_max_rows` | most rows one bulk run covers; 0 is not bulk-runnable; at most 1000 | 0 |

### `(forge.v1.admin_field)`

| Field | On | Meaning |
|---|---|---|
| `from_row` | request field | the subject row's column that prefills it (needs `subject`) |
| `hidden` | request field | not shown in the form: prefilled by `from_row`, or optional and left unset |
| `label` | request field | the form label (default: the field name, spaced) |
| `redact` | response field | cleared before an operator sees it, like `debug_redact` |
| `row_subject` | repeated message field of a response | each item is a row of this subject (a table, as an action's `subject` names it), so a result table can offer that subject's actions on every row |

`[debug_redact = true]` on a response field is honoured the same way as
`redact`.

### Row actions on a result list: `row_subject`

A read action that returns a list (a customer's machines, a page of
coupons) can mark the list as rows of a subject, so each row offers the
actions declaring that subject, prefilled by their `from_row` fields from
the item, the way a data-browser row does:

```proto
message GetCustomerResponse {
  // The customer's machines; each row offers the daemons actions.
  repeated Daemon daemons = 3 [(forge.v1.admin_field) = {row_subject: "daemons"}];
}
```

An action declaring `subject: "daemons"` (say `SuspendDaemon`, whose
`daemon_id` takes `from_row: "id"`) is then offered on each item, its
`daemon_id` prefilled from the item's `id` field. It works at any depth (a list inside a nested
message), and only on a repeated message field: on any other field the
manifest records nothing and lint reports it. `forge generate` marks the
field's schema in the response schema `x-forge-row-subject: "daemons"`
(`adminaction.RowSubjectKeyword`). **Declared only today**: the manifest
carries it, but the Forge console does not yet render result lists as
tables with row actions, so nothing offers the rows until it does.

## What `forge generate` writes

- **`gen/forge_admin_actions/<package>.<Service>.json`**, one file per service
  that declares an action (one file per service, so two branches adding
  actions to different services never conflict). Each is a document of schema
  `forge.dev/admin-actions/v1` (`forge/pkg/adminaction`: `Manifest`,
  `Action`, `Field`; `ReadManifest` reads the directory back as one
  document, `Decode` validates one file; the same names live in the
  standard-library-only `forge/pkg/adminaction/manifest`, for a reader that
  needs the manifest and nothing else). Per action: `id` (the rpc's full
  proto name), `procedure`, `service`, `method`, `audience`, `label`, `help`,
  `roles`, `subject`, `fields`, `confirm`, `reason`, `idempotent`,
  `impersonate`, `dangerous`, `user_callable`, `dry_run`, `bulk_max_rows`,
  `mutating`, `request_schema` and `response_schema` (self-contained JSON
  Schemas with field help and validation; redacted response properties carry
  `x-forge-redact: true`, and row lists `x-forge-row-subject: "<subject>"`), and `schema_digest`. The defaults above are
  applied, so a reader needs no proto knowledge. A project with no action has
  no such directory. An env enabling admin actions records each entry in its
  release shape (`shape.admin_actions.actions`, with `manifest_digest`), so the
  control plane works from the recorded release, never the repo; its
  `schema_digest` is unchanged by a JSON re-encoding (it is taken over the
  compact, HTML-escaped schema).
- **`procedures_gen.go`** in the middleware package gains `AdminProcedures`
  (every action's procedure) and `AdminOnlyProcedures` (those not
  `user_callable`): the sets the listeners derive from the same descriptors.
- **`internal/app/admin_listener.go`**, once (above).

`forge generate` refuses `admin` on a streaming rpc (an action is one request
and one response) and a `bulk_max_rows` outside 0..1000.

## Lint (warn-first)

`forge lint --conventions` runs six rules. The first four warned in v1.40.0
and gate from v1.41.0; `forgeconv-admin-processes` and
`forgeconv-admin-row-subject` warn in v1.50.0 and gate from v1.51.0:

| Rule | Finds |
|---|---|
| `forgeconv-admin-described` | an action rpc with no leading comment; request fields with no comment |
| `forgeconv-admin-roles` | an action naming no role, or a role that is not lower_snake |
| `forgeconv-admin-shape` | `admin` on a streaming rpc; `from_row` without `subject`; `hidden` on a field neither prefilled nor optional; an optional reason on a mutating rpc; `dangerous` with `bulk_max_rows`; `bulk_max_rows` outside 0..1000 |
| `forgeconv-admin-subject` | a `subject` no migration creates, or a `from_row` naming no column of it (silent when the project has no migrations) |
| `forgeconv-admin-row-subject` | a `row_subject` naming a subject no action declares; on a response field that is not a repeated message; on a request field (warns in v1.50.0, gates from v1.51.0) |
| `forgeconv-admin-processes` | a `forge.processes.yaml` that does not decode, sits ignored beside `//forge:root` processes, names a service no proto defines, or serves no process for a service declaring an action; and actions in a project with neither roots nor the file |

## Choosing actions

- An action is for an operator fixing one customer's problem, not a second
  API: prefer task-shaped rpcs (`RefundOrder`, `ResetMFA`) over exposing CRUD.
- Mark anything irreversible `dangerous`, and give every mutation a
  required reason (the default): the reason is the audit trail.
- Keep the handler's own checks for a `user_callable` action: it runs for
  end users (`GetUser`) and for operators (`GetOperator`), and must tell them
  apart.

Related: `forge skill load api-mcp` (the same rpcs as MCP tools for agents),
`forge skill load activity` (what a run records), `forge skill load auth`.
