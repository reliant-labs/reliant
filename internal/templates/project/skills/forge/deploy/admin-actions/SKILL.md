---
name: deploy/admin-actions
description: "`admin_actions = forge.AdminActions {…}` on an env's Bundle — whether operators may run the app's admin rpcs against that env (off by default), who holds each app role there (members by email, org roles), the approvals rule, impersonation, the per-operator rate and bulk caps, the operator-key generation, per-action overrides, what the release shape records for each action (its whole generated manifest entry and the one workload serving it), what an enabled env renders onto the workloads whose process serves an action (the never-routed forge-admin port, FORGE_ADMIN_* env, the keys Secret, the NetworkPolicy rule), and what forge refuses. Not runnable yet: no control plane advertises `serves-admin-actions` or `delivers-admin-keys` yet, so `forge env deploy` refuses an enabled declaration. Use before turning on admin actions in an env, or to review who may operate it."
---

# Admin actions

An **admin action** is one of the app's own rpcs that an operator (a member of
your Reliant org, not a user of the app) may run against a deployed env: refund
an order, resend a receipt, unlock a user. The control plane authorizes and
audits each run and calls the app on an internal admin port with a short-lived
operator token, so operators need no account in the app's own sign-in.

The rpc declares that it is an action; **each env decides whether to offer
it**, and to whom. This skill is the env half: `Bundle.admin_actions` in
`deploy/kcl/<env>/main.k`.

## Status: the app half works, the control plane does not yet

What works today:

- the declaration below renders, is checked, and is recorded in the env's
  release shape (`shape.admin_actions`, the bundle feature
  `shape-admin-actions`), with every action the project declares — its
  generated manifest entry and the workload that serves it (below);
- an enabled env renders the admin listener's port, env and keys onto each
  forge-built service whose process serves an action (below), and the app's
  generated admin listener serves the rpcs declaring `admin` to verified
  operator tokens (`forge skill load api-admin`);
- `forge env deploy` **refuses** an env that enables admin actions unless its
  control plane advertises `serves-admin-actions` **and**
  `delivers-admin-keys`. No control plane advertises them yet, so enabling
  admin actions on a hosted env is refused today, by design: an env must never
  believe actions are on while nobody can run one.

Not built yet: the control plane that mints operator tokens and delivers each
env's keys, the console's Actions area and the CLI.

## Off by default, per env

```kcl
# deploy/kcl/prod/main.k
admin_actions = forge.AdminActions {
    enabled = True
    roles = {
        support = forge.AdminRole {members = ["ana@acme.test", "bo@acme.test"]}
        billing = forge.AdminRole {org_roles = ["admin"]}
    }
    approvals = forge.Approvals {mode = "enforce", required = 1, requester_counts = False, approver_roles = ["admin"]}
    actions = {
        "OrderService.RefundOrder" = forge.AdminActionPolicy {roles = ["billing"], bulk_max_rows = 20}
        "UserService.DeleteUser" = forge.AdminActionPolicy {enabled = False}
    }
}
```

Unset, or `enabled = False`, offers nothing: no operator token is minted for
the env, no keys are delivered, and the app starts no admin listener. Nothing
is recorded in the shape, so an env that never opts in renders and hashes as
it did before admin actions existed. Each env opts in on its own; turning
actions on in staging never turns them on in prod.

## Who may run an action

Two layers, both required:

1. **The env-bound `admin:invoke` grant** in the control plane decides who may
   operate this env at all. It is managed where the other env grants are.
2. **`roles`** maps each app role an action names (in its proto) to who holds
   it in THIS env: org members by email (`members`) and org roles whose every
   member holds it (`org_roles`: `owner`, `admin`, `member`). An org owner
   holds every role. A role nobody holds here is shown as unheld, not refused.

Role names are lower_snake (`support`, `billing_admin`), as the proto names
them.

## The rest of the block

| Field | Default | Meaning |
|---|---|---|
| `approvals` | none | a `forge.Approvals` rule every mutating action needs before it runs; always `mode = "enforce"` (see `deploy/delivery-policy/approvals` for its fields) |
| `impersonation` | `False` | lets an action that declares `impersonate` run "as user X"; both must say so |
| `rate_per_minute` | `30` | actions one operator may run per minute in this env (1 to 600) |
| `bulk_max_rows` | `100` | the env's cap on one bulk run, over the proto's own cap (0 to 1000; 0 = no bulk runs) |
| `key_generation` | `1` | the env's operator-key generation: bump it to rotate the signing key |
| `port` | `9444` | the admin listener's port (`forge-admin`); never routed, exposed or given a domain |
| `actions` | `{}` | per-action overrides, keyed `"Service.Method"` (or `"pkg.Service/Method"` when two packages share the short name) |

A `forge.AdminActionPolicy` hides an action here (`enabled = False`), replaces
its roles or its approvals rule, or lowers its bulk cap. An override naming an
rpc the project does not declare as an action is refused when the env's shape
is projected (`forge env deploy`, a release cut), as is any override in a
project that declares no action.

## Which workload serves an action

`forge generate` writes the project's actions to `gen/forge_admin_actions/`
(one file per proto service) and its processes to
`gen/forge_service_catalog.json`: each `//forge:root` process, by the command
path that runs it (`server`, `server api`), with the services its route sets
serve. A project that composes its servers by hand (no `//forge:root`, so no
catalog) declares its processes and their services in `forge.processes.yaml`
instead (`forge skill load api-admin`, "Which process serves an action"); when
both exist the roots win. An action is served by the env's workloads that are forge-built
`service`s on `forge.OnCluster` or `forge.OnHosted`, run the module's binary
(the workload's `command`, else its `forge.GoBuild` `cmd`, is the binary
`forge.yaml` names) and run a process serving the action's service (the
workload's `args` are that command path).

Every render forge drives binds this join as the reserved option
`forge_admin_serves`, so only those workloads get the admin port below; a
plain `kcl run`, or a project that declares no action, gives no workload one.

When the shape is projected, each action the env leaves enabled must be served
by **exactly one** workload — the control plane calls one admin listener — and
is refused otherwise, naming the rpc and the override that would disable it:

```kcl
actions = {"acme.orders.v1.OrderService/RefundOrder" = forge.AdminActionPolicy {enabled = False}}
```

An action the env disables needs no workload.

## What the release shape records

`shape.admin_actions` is the env's policy (the fields above) plus
`manifest_digest` (the sha256 of the project's whole manifest) and `actions`,
sorted by procedure. Each action is its generated manifest entry, flat, with
the env's effective policy beside it — everything a control plane needs to
list, render, check and call it without reading the project:

| JSON field | From |
|---|---|
| `id`, `procedure`, `service`, `method`, `audience` | the rpc |
| `label`, `help`, `subject`, `fields` (each request field's `json_name`, `label`, `from_row`, `hidden`) | the proto's `admin` and `admin_field` options and comments |
| `request_schema`, `response_schema`, `schema_digest` | JSON Schemas of the request and response (buf.validate folded in; response fields to clear carry `x-forge-redact`) |
| `confirm`, `reason`, `idempotent`, `impersonate`, `dangerous`, `user_callable`, `dry_run`, `mutating` | the proto's declaration, defaults applied |
| `workload` | the one workload serving it here (`""` only for a disabled action no workload serves) |
| `disabled`, `roles`, `approvals`, `bulk_max_rows` | the env's effective policy: the override, else the proto's roles; the least bulk cap of proto, override, env and 1000 (always 0 for a `dangerous` action) |

## What an enabled env renders

On each workload serving an action (above: a forge-built `service` on
`forge.OnCluster` or `forge.OnHosted` running a process that serves one; a
worker, a third-party image, or a service running another process gets none of
it):

| Rendered | Value |
|---|---|
| port | `forge-admin` at `port` (9444), `appProtocol: h2c`, never exposed, no domain |
| `FORGE_ADMIN_ADDR` | `:9444` — the app's admin listener binds only when it is set |
| `FORGE_ADMIN_IMPERSONATION` | `true`, only when `impersonation = True` |
| keys, issuer, audience | a cluster workload: files `FORGE_ADMIN_{JWKS,ISSUER,AUDIENCE}_FILE` under `/var/run/secrets/forge/admin`, an optional volume of the Secret `forge-admin-jwks` (or the ConfigMap of that name, with `keys_object = "config_map"`); a hosted one: optional managed secrets `RELIANT_ADMIN_JWKS`, `RELIANT_ADMIN_ISSUER`, `RELIANT_ADMIN_AUDIENCE` |
| NetworkPolicy | the workload's ingress policy admits `forge-admin` only from the control plane's executor range on Reliant Cloud, and from no one on a cluster you operate (the control plane reaches it by port-forward, which NetworkPolicy does not govern); never from the namespace |

Everything is optional to the pod: it starts before the first key delivery,
and the admin listener answers `Unavailable` until the keys arrive. A disabled
env renders none of it, so the app binds no admin listener. The app's own kill
switch is `FORGE_ADMIN_ACTIONS_DISABLED=true` in the workload's env.

## The operator keys

The control plane holds one signing key per env and delivers its public JWKS,
with the issuer and audience its tokens carry, to the workloads that serve
actions as a control-plane secret of kind `admin_jwks` (keys `jwks.json`,
`issuer`, `audience`): the Kubernetes Secret `forge-admin-jwks`, one per
cluster namespace (listed in the env's `control_plane_secrets`, so the
cluster must be connected), or the managed secrets above on Reliant Cloud. It
is **derived** from this block; declaring one in `Bundle.control_plane_secrets`
is refused. `enabled = False` withdraws it, which refuses every operator token.

`keys_object = "config_map"` makes that object a ConfigMap instead of a
Secret: the document is public, and a control plane or cluster policy that
keeps Secret writes to one tool (External Secrets, say) can deliver it without
an exception. It needs a control plane advertising
`delivers-admin-keys-config-map`; `forge env deploy` refuses it otherwise. The
default is `"secret"`. Either way, write access to the object decides which
keys the app trusts, so grant it as narrowly.

For a connected cluster, re-run `forge cloud cluster connect <cluster> --env
<env> --context <context> --delivery-config-map <namespace>/forge-admin-jwks`
for `keys_object = "config_map"` (repeat the flag for every serving namespace).
For the default Secret use `--delivery-secret <namespace>/forge-admin-jwks`
instead. Include any other delivery grants you already need on the same run.
The derived object is not an applied manifest, so the render-derived apply
grant does not authorize delivery. Connect installs name-scoped permissions
and a fail-closed admission guard before granting create; the ConfigMap flag
grants no Secret permissions.

## Loosening is a policy change

Enabling the block, adding members or roles, dropping or lowering approvals and
turning impersonation on all widen who can change production data. Review them
like any delivery-policy change: they belong in the same pull request review
as the code, and a control plane may hold a loosening for review before it
applies.

## What forge refuses

| Declared | Why it is refused |
|---|---|
| `enabled = True` on an env with no `control_plane` | the control plane authorizes, audits and signs every action and holds the keys |
| `enabled = True` to a control plane that does not advertise `serves-admin-actions` and `delivers-admin-keys` (refused by `forge env deploy`, not at render) | nobody could run an action while the env believes they are on; set `enabled = False` until it is upgraded |
| a role key that is not lower_snake, an `org_roles` entry other than `owner` / `admin` / `member`, a member with a space or named twice | the role could never match an action, or the holder is unreadable |
| `approvals` (env-wide or per action) not in `enforce` | an audited rule would ask nobody before an action ran |
| `rate_per_minute` outside 1–600, `bulk_max_rows` outside 0–1000, `key_generation` below 1, `port` at or below 1024 | out of range |
| an `actions` key that is not `Service.Method` or `pkg.Service/Method`; a per-action `roles = []` (hide it with `enabled = False`) | it names no rpc, or nobody but an owner could run it |
| a `control_plane_secrets` entry of kind `admin_jwks` | derived from `admin_actions`, never declared |
| a workload port named `forge-admin`, or on the admin port's number | the admin port is forge's, and internal |
| an action the env leaves enabled that no workload serves, or more than one does (refused when the shape is projected) | the control plane calls exactly one admin listener; disable the action in this env, or run its process in one workload |
| a `forge.HTTPRoute` or `forge.GRPCRoute` to a workload on the admin port, or any object in the applyable stream (a raw `forge.Manifests` route or Ingress included) whose backend is a workload's `forge-admin` port | `admin port forge-admin is internal: it can never be routed`; pkg/deploy also refuses `expose` on it, so a control plane renders the same |
