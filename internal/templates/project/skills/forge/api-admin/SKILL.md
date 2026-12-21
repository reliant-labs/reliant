---
name: api-admin
description: Offer your app's rpcs as admin actions (refund an order, reset a user's MFA, replay an event) with `(forge.v1.method).admin` and per-field `(forge.v1.admin_field)` — roles, row subject, typed confirmation, required reason, impersonation, dry run and bulk limits; what `forge generate` writes (gen/forge_admin_actions/, AdminProcedures in procedures_gen.go, internal/app/admin_listener.go); the internal admin listener that serves actions to operator tokens and the public listener's 404 for admin-only rpcs; the four warn-first lint rules; `forge admin list|call|runs|approve|decline` (hosted envs through the control plane, cluster envs over a port-forward). Nothing can run an action yet: no control plane serves AdminActionsService, mints operator tokens or delivers their keys.
---

# Admin actions from your rpcs

An admin action is an rpc an operator runs against a deployed env: refund an
order, reset a user's second factor, replay a stuck event. You declare which
rpcs are actions, and for whom, in the proto, next to the rpc. Nothing is an
action until an rpc says so, and there is no service-wide switch: each action
is its own decision.

## What works today, and what does not yet

The app half is shipped; the control plane that runs actions is not:

| Piece | State |
|---|---|
| `(forge.v1.method).admin`, `(forge.v1.admin_field)` | shipped: parsed, validated, linted |
| `gen/forge_admin_actions/<service>.json` (the manifest) | shipped: written by `forge generate` |
| `AdminProcedures` / `AdminOnlyProcedures` in `procedures_gen.go` | shipped |
| **admin-only rpcs answer 404 on the public listener** | shipped: enforced at runtime, in every env |
| the app's internal admin listener (`internal/app/admin_listener.go`, port `forge-admin`) | shipped: serves actions to verified operator tokens only |
| the per-env `forge.AdminActions` switch and its render (port, env, keys Secret, NetworkPolicy) on the workloads whose process serves an action | shipped: `forge skill load deploy/admin-actions` |
| each env's release shape records every action's manifest entry and the one workload serving it | shipped: refused at projection when an enabled action has no single serving workload |
| the control plane that authorizes, audits, mints tokens and delivers keys | **not shipped**: `forge env deploy` refuses an env enabling actions until it advertises them |
| `forge admin list/call/runs/approve/decline` (below) | shipped in the CLI; answers exit 2 "this control plane does not serve admin actions yet" until the control plane does |
| the Forge console's Actions area, workflow steps | not shipped |

So today no operator can run an action, but **declaring `admin` already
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

`[debug_redact = true]` on a response field is honoured the same way as
`redact`.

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
  `x-forge-redact: true`), and `schema_digest`. The defaults above are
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

`forge lint --conventions` runs four rules, warnings in v1.40.0 that gate from
v1.41.0:

| Rule | Finds |
|---|---|
| `forgeconv-admin-described` | an action rpc with no leading comment; request fields with no comment |
| `forgeconv-admin-roles` | an action naming no role, or a role that is not lower_snake |
| `forgeconv-admin-shape` | `admin` on a streaming rpc; `from_row` without `subject`; `hidden` on a field neither prefilled nor optional; an optional reason on a mutating rpc; `dangerous` with `bulk_max_rows`; `bulk_max_rows` outside 0..1000 |
| `forgeconv-admin-subject` | a `subject` no migration creates, or a `from_row` naming no column of it (silent when the project has no migrations) |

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
