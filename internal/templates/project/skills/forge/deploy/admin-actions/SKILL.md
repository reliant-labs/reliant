---
name: deploy/admin-actions
description: "`admin_actions = forge.AdminActions {…}` on an env's Bundle — whether operators may run the app's admin rpcs against that env (off by default), who holds each app role there (members by email, org roles), the approvals rule, impersonation, the per-operator rate and bulk caps, the operator-key generation, per-action overrides, and what forge refuses. DECLARED ONLY today: no control plane advertises `serves-admin-actions` or `delivers-admin-keys` yet, so `forge env deploy` refuses an enabled declaration. Use before turning on admin actions in an env, or to review who may operate it."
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

## Status: declared only

What works today:

- the declaration below renders, is checked, and is recorded in the env's
  release shape (`shape.admin_actions`, the bundle feature
  `shape-admin-actions`);
- `forge env deploy` **refuses** an env that enables admin actions unless its
  control plane advertises `serves-admin-actions` **and**
  `delivers-admin-keys`. No control plane advertises them yet, so enabling
  admin actions on a hosted env is refused today, by design: an env must never
  believe actions are on while nobody can run one.

Not built yet: the rpc annotation and the generated action manifest, the app's
admin listener, the operator tokens and their keys, the console's Actions area
and the CLI. Until those land, `enabled = True` is a reviewed declaration of
intent, nothing more.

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
its roles or its approvals rule, or lowers its bulk cap. Once the release
carries the generated action manifest, an override naming an rpc the release
does not offer is refused when the env's shape is projected.

## The operator keys

The control plane holds one signing key per env and delivers its public JWKS
to the workloads that serve actions as a control-plane secret of kind
`admin_jwks` (key `jwks.json`): the Kubernetes Secret `forge-admin-jwks` on a
cluster, the managed secret `RELIANT_ADMIN_JWKS` on Reliant Cloud. It is
**derived** from this block; declaring one in `Bundle.control_plane_secrets`
is refused. `enabled = False` withdraws it, which refuses every operator token.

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
