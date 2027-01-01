---
name: deploy/delivery-policy/changes
description: Changing an env's delivery policy — strengthening is immediate; LOOSENING it (a control's mode lowered, an env dropped from health_gate.after, a required gate removed, approvals lowered or widened, a vulnerability threshold raised, …) needs a person who is an org owner or admin and `forge env deploy --policy-change-reason "<why>"` on a control plane that enforces the ratchet. What counts as loosening, the refusals (exit 9, `--json` `policy_change`), why a pipeline or agent never loosens a policy, and what is enforced where.
---

# Changing an env's delivery policy

Every deploy re-declares the env's `delivery_policy` in its shape. Without a
ratchet, the pipeline a two-person rule or a health gate exists to bind could
drop that rule in KCL and deploy it in one step. So a control plane that
enforces the **delivery-policy ratchet** compares each declaration with the
policy it holds for the env, and refuses one that **loosens** it unless:

1. the caller is a **person**, signed in as themselves (`forge login`, or a
   person's own token): never an org automation token, a token bound to a
   daemon, or one issued to an MCP client;
2. that person is an org **owner or admin**, read at the time of the deploy;
3. the deploy carries **`--policy-change-reason "<why>"`**;
4. where the stored policy has `approvals.required` > 1, an org **owner**
   makes the change: the approvers' sign-off on a policy change is not
   collected yet, so an owner stands in, and that is recorded.

The refusal is judged before anything is written, so a refused declaration
changes nothing. An admitted loosening is recorded on the env as the activity
event `weaken_delivery_policy`, with the reason and every loosening.

A deploy that is not refused can still leave the policy as it was. forge then
prints the control plane's own message on stderr (`warning:` where the policy
stays, `note:` otherwise) and still exits 0: read it before you report a policy
as loosened.

**Strengthening is immediate**, from anyone who may deploy the env. So is an
env's **first declaration**: there is no stored policy to loosen.

```bash
# deploy/kcl/prod/main.k drops staging from health_gate.after, then a person runs:
forge env deploy prod v1.4.0 --policy-change-reason "staging retired; prod now gates on canary"
```

Every command that declares an env's shape takes the flag and sends it on its
declaration: `forge env deploy` (both with a release and without one), and
`forge env build` (a plain build, and a cut's first declaration of an env). A
declaration that loosens nothing ignores it.

## What counts as loosening

A **lower mode** loosens (`enforce` → `audit` → `off`). A control's parameters
are judged only while its mode is not `off`, before and after.

| Control | Loosening |
|---|---|
| `health_gate` | an env removed from `after` |
| `required_gates` | a name removed from `names` |
| `approval_hook` | removed, or its `url`/`argv` changed: the hook is the approver |
| `approvals` | `required` lowered; `approvers` emptied (anyone) or an approver added |
| `signing` | `key`, `key_ref`, `oidc_issuer` or `oidc_subject` changed: who may sign |
| `trusted_builder` | a builder added |
| `vuln_gate` | `block_severity` raised, `block_kev` turned off, `fixable_only` turned on |
| `bundle_kinds`, `license_gate` | `allow` emptied or widened; a `deny` entry removed |
| `provenance_sbom`, `flux_verify`, `admission_verify`, `signed_promotions` | mode only |

Not judged: vulnerability and license **exemptions** (each is per finding,
with its own reason and expiry: the routine valve for a blocked deploy), the
vulnerability gate's `warn_severity` (it never blocks), and a hook's
`timeout_seconds` (a timed-out hook denies). A shape with no `delivery_policy`
is the defaults, never "off".

## The refusals

Each refusal lists every loosening (`health_gate.after: removed staging`,
`approvals.required: 2 → 1`) and exits **9**: nothing happens until a person
acts, and re-running the same command changes nothing.

| `error_reason` | Who must act |
|---|---|
| `delivery_policy_change_reason_required` | an org owner or admin re-runs with `--policy-change-reason "<why>"` |
| `delivery_policy_change_quorum_required` | the policy enforces approvals by several people: an org owner re-runs with the reason |
| `person_login_required` | the deploy ran on an automation token: a person signs in as themselves and runs it from their own shell |
| `admin_required` | the person is below owner or admin: an owner or admin runs it |

Or keep the policy: restore it in the KCL and deploy a new release, which needs
no person and no reason. A `delivery_policy` block with only default values is
not recorded (`deploy/delivery-policy/vuln-gate`), so state one that is not.

`--json` carries `error_reason` and `policy_change`:

```json
{"error_reason": "delivery_policy_change_quorum_required",
 "policy_change": {
   "env": "prod", "env_id": "…",
   "changes": ["health_gate.after: removed staging", "approvals.required: 2 → 1"],
   "loosenings": [
     {"control": "health_gate", "field": "after", "from": "staging", "summary": "health_gate.after: removed staging"},
     {"control": "approvals", "field": "required", "from": "2", "to": "1", "summary": "approvals.required: 2 → 1"}],
   "required_approvals": 2}}
```

`changes` is always there: each loosening as one line, as the control plane
names it. `loosenings` is the same list field by field (an empty `from` is
something added, an empty `to` something removed), with `env_id` and
`required_approvals` (how many approvers' sign-off the change needs). Those
three come from the refusal's structured `DeliveryPolicyWeakenings` detail and
are absent from a control plane that does not send it; forge then reads `env`
and `changes` from the refusal's message. Branch on `loosenings[].control` and
`.field`, never on the `changes` text.

## Never from a pipeline or an agent

`--policy-change-reason` is refused (exit 9) before anything is built when the
run is automation: under CI (`CI`, `GITHUB_ACTIONS`, or a GitHub, GitLab or
Buildkite run identity), with `--actor`, or with a machine token in
`FORGE_CONTROL_PLANE_TOKEN`. The control plane would refuse that caller anyway.
A pipeline that meets a loosening refusal stops; an agent never adds the flag
itself: it asks its person whether the loosening is intended, and either they
run the command or the KCL keeps the control.

## Where it is enforced

| Env | Loosening |
|---|---|
| With a control plane that has the ratchet (rolling out on Reliant Cloud) | **enforced**, as above |
| With an older control plane | **not judged**: it ignores the reason and records the new policy like any declaration. It advertises nothing for this, so forge cannot tell you which you have; a refusal is how you learn it is on |
| With no control plane (self-hosted) | **not judged**: the policy is whatever the env's KCL says; review changes to `delivery_policy` in code review (CODEOWNERS on `deploy/kcl/<env>/`) |

## Next

- The controls and their defaults: `deploy/delivery-policy`.
- The promotion health gate: `deploy/delivery-policy/health-gate`.
