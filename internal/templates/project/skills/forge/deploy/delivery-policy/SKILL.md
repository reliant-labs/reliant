---
name: deploy/delivery-policy
description: What an env's releases must prove before they ship — `forge.DeliveryPolicy`, the per-env controls (trusted builder, signing (bundles by the control plane; images by forge, with your own KMS key or keyless Sigstore), provenance/SBOM, Flux verification, admission verification, signed promotions, vulnerability gate, bundle kinds, approvals and their rules, the promotion health gate and its soak, deploy freezes, the SLO error budget, required gates, the approval hook, DORA), their off/audit/enforce modes and defaults (signing and flux_verify depend on whether the env has a control plane), what bundle signing proves, what is mandatory and NOT in the policy, and which controls are recorded but not enforced yet.
---

# Delivery policy

`Bundle.delivery_policy` declares per-env release requirements: builder, signatures,
no blocking vulnerabilities and enough approvals. forge **validates and records
these declarations in the release shape**. **Recording a control is not enforcing
it.** A control plane judges only what it supports (below). For an env with no
control plane forge enforces the controls it can: `vuln_gate`, `provenance_sbom`,
`license_gate`, image `signing` with your own key (and `flux_verify` beside it on
an `applier = "flux"` env), `required_gates`, `approval_hook`, `freeze` and the
health gate's `min_soak` / `require = "ran"`.

## What Reliant Cloud enforces today

The name in parentheses is the capability a control plane advertises for it, where
there is one.

| Setting | On Reliant Cloud |
|---|---|
| `required_gates`, `approval_hook` | **enforced** (`enforces-promotion-checks`) |
| `health_gate` | **enforced** (`shape-health-gate`), with `min_soak` / `require = "ran"` (`enforces-promotion-soak`); `require = "traffic"` is **not offered yet** (`enforces-health-gate-traffic` is not advertised) |
| `freeze` | **enforced** (`enforces-deploy-freeze`); `override = "approval"` admits no override, as no approvals are collected |
| `error_budget` | **enforced** (`enforces-error-budget`) |
| `signing` with the org's key (`key = "org_kms"`, bundles) and `flux_verify` of those signatures | **enforced**: the platform's signing ceiling is `enforce` |
| `signing` with a `customer` or `keyless` key (images) | **not enforced** (`enforces-image-signing` is not advertised). Keep `flux_verify` at `audit` with such a key: the platform verifies only its own, so `enforce` refuses the promotion |
| `vuln_gate`, `provenance_sbom` (the SBOM) | judged where the control plane advertises `enforces-vuln-gate`; `enforce` refuses only from a recorded policy (`deploy/delivery-policy/vuln-gate`) |
| `license_gate` | judged only where the control plane advertises `enforces-license-gate` (`deploy/delivery-policy/license-gate`) |
| `approvals` | **not enforced**, head count or rules (`enforces-approvals` is not advertised) |
| `trusted_builder`, `admission_verify`, `signed_promotions`, `bundle_kinds` | **not enforced**: recorded only (`enforces-trusted-builder`, `enforces-admission-verify`, `enforces-signed-promotions`, `enforces-bundle-kinds` are not advertised) |
| the provenance half of `provenance_sbom` | **not enforced**: recorded only |
| `dora` | recorded, not counted yet; it never blocks |

**Not enforced** means Reliant Cloud refuses no promotion for that setting,
whatever its mode. For another control plane, what it advertises decides.
`forge env deploy` warns when a recorded-only setting is `enforce`
(`delivery_policy_note` in `--json`), reading this checkout's policy;
`--explain`, `--dry-run` and `--offline-ledger` do not warn.

## Declaring a policy

```kcl
delivery_policy = forge.DeliveryPolicy {
    health_gate    = forge.HealthGate {after = ["staging"]}      # needs a control plane
    required_gates = forge.RequiredGates {names = ["e2e"]}       # mode defaults to "enforce"
    freeze         = forge.Freeze {windows = [                   # likewise
        forge.FreezeWindow {name = "weekend", weekly_start = "Fri 15:00", weekly_end = "Mon 09:00", reason = "no weekend deploys"}
    ]}
}
```

Declaring any of these also records `vuln_gate` and `provenance_sbom` at their
`enforce` default (`deploy/delivery-policy/vuln-gate`).

Unset uses defaults. Name only changed controls.
The SBOMs and scans behind `vuln_gate` and `provenance_sbom`, and every `forge vuln` verb: `vuln`.

## Modes

| Mode | Means |
|---|---|
| `off` | the control does nothing |
| `audit` | records the verdict and alerts; **never blocks** |
| `enforce` | blocks |

## The controls, their defaults, and where each is enforced

**What Reliant Cloud enforces is in the table at the top. The table below says
what each control does, where it is judged and what is still to be built.** forge
validates and records every control. For the recorded ones the enforcement points are
control-plane work that has not landed: a control set to `enforce` is a
**declaration of intent**, in the shape and the ledger, and nothing refuses a
release because of it. "Enforced by" names the work that makes it real.

Only an env with a control plane gets its **bundles** signed (by the platform).
Any env gets its **images** signed when `signing` names your own key
(`customer` or `keyless`): the cut signs and attests each image it pushed
(cosign, SLSA provenance), and the promote verifies them — forge's for an env
with no control plane, the control plane's (from the registry, no client can
skip it) for one with it that sets `signing.control_plane_verifies = True` and
advertises `enforces-image-signing` (Reliant Cloud does not yet).
Without that opt-in a control-plane env's `customer`/`keyless` control is
recorded only, as before the opt-in existed (deprecated; forge warns). Load
`deploy/delivery-policy/signing`.

| Control | Default | Why that default | `enforce` does | Enforced by | Status |
|---|---|---|---|---|---|
| `signing` | **audit** with a control plane; **off** without one | the platform signs every recorded bundle for you; enforcing it refuses a rollback to a release recorded before signing, so an env opts in | Promote refuses a bundle without a published, verified signature by the org's key (`key = "org_kms"`: a per-org OpenBao transit key the control plane holds). `audit` signs, verifies server-side, records the verdict and alerts, never blocks | control-plane delivery signer + publisher (bundles); forge at the cut (images, `customer`/`keyless`), and at the promote: forge before its promotion write (no control plane), the control plane in its promotion transaction (with one) | **bundles: enforced** (control plane). **Images: signed by forge, enforced** with their SLSA provenance (`signature_missing` / `signature_invalid` / `provenance_missing` / `provenance_invalid`, and on a control plane `signature_unverified`) by forge on a self-hosted env and by a control plane that advertises `enforces-image-signing` (Reliant Cloud does not yet) |
| `provenance_sbom` | **enforce** | secure by default: every cut writes one. Warn first (`…/vuln-gate`) | every artifact a release ships has an SBOM (`vuln` skill); a self-hosted promotion of a release that lacks one is refused `sbom_missing`; SLSA provenance is attested beside an image forge signs (`signing`), not verified yet | forge, before its promotion write, for an env with no control plane (rollout row `sbom-required`); a control-plane env: the control plane at promote; provenance: forge F15, control-plane C13 | **SBOM half: enforced by forge** for a self-hosted env (warn first); a control-plane env: by a control plane that advertises `enforces-vuln-gate`, from a recorded policy. **Provenance half: recorded, not enforced yet** |
| `flux_verify` | **audit** with a control plane; **off** without one | as `signing` | the converger writes `OCIRepository.spec.verify` (cosign, the org's public keys in the hub Secret `delivery-signing-keys`), so the hub applies only what the control plane signed; Promote refuses an unverified bundle. `audit` records the verdict and alerts, writes no `spec.verify`. On an `applier = "flux"` env signing with a `customer` or `keyless` key, forge's deploy signs the bundle it publishes and writes the env's own `spec.verify` (`deploy/flux/self-hosted`) | control-plane converger; forge's deploy and the env's Flux (`applier = "flux"`) | **enforced** (control plane; self-hosted Flux with your own key) |
| `trusted_builder` | **audit** | enforcing refuses an artifact built on a laptop or an unlisted CI, so it can block a deploy | RecordBundle refuses a bundle whose provenance names a builder or repo not allowed; the registry issues push tokens to builder identities only | forge F14 (`--builder`); control-plane C14 | recorded, not enforced yet |
| `admission_verify` | **audit** | a pod without a valid signature cannot start; turning this on before every running image is signed takes the env down | the env's namespaces are opted in to Sigstore policy-controller; unsigned images are denied (`audit`: warn only) | forge F17 (policy render); control-plane C15 | recorded, not enforced yet |
| `signed_promotions` | **audit** | the converger refuses an unsigned or replayed promotion; a signing outage then blocks every deploy | a promotion is an in-toto statement signed by the org's pipeline identity; the converger and a webhook verify it, including `previous_digest` | forge F18; control-plane C13, C16 | recorded, not enforced yet |
| `vuln_gate` | **enforce**; **audit** when `provenance_sbom` is `off` and no mode is declared | a release must prove it ships no known KEV or fixable critical, as it must pass lint and tests; no SBOM, nothing to scan. Warn first (`…/vuln-gate`) | grype over the release's SBOMs, judged as `…/vuln-gate` says: a KEV-listed advisory or a fixable critical blocks; unscanned is never a pass. Self-hosted: refused `vuln_gate_blocked` / `vuln_gate_unscanned` (exit 4) | forge, before its promotion write, for an env with no control plane (rollout row `vuln-gate`); a control-plane env: the control plane scans the SBOM it is sent and judges at promote, once it advertises `enforces-vuln-gate` | **enforced by forge** for a self-hosted env (warn first); a control-plane env: by a control plane that advertises `enforces-vuln-gate`, from a recorded policy |
| `bundle_kinds` | **audit** | a narrowing can reject a bundle that built yesterday | narrows the kinds a bundle may carry for this env (`allow` / `deny`), on top of the mandatory ingest baseline; empty lists narrow nothing | control-plane C19 (ingest) | recorded, not enforced yet |
| `approvals` | **audit** | `enforce` makes every promotion wait for a person | nothing yet. Once enforced: a promotion stays pending until `required` distinct people approve; `--yes` cannot bypass it; rules: `approver_roles`, `requester_counts` (four eyes), `expires`, `exempt_rollback` (`deploy/delivery-policy/approvals`) | control-plane C12 | recorded, not enforced yet, head count or rules: Reliant Cloud does not advertise `enforces-approvals` |
| `health_gate` | **enforce**, gating nothing until `after` names an env | the order is declared, never inferred: declaring `after` is the opt-in | a promotion of release R is refused until every env in `after` holds a PASS release-health verdict for R; see `deploy/delivery-policy/health-gate`; `min_soak` and `require = "ran"` | the control plane, at promote, in the promotion's transaction | **enforced** by a control plane that advertises `shape-health-gate`; recorded only by one that does not, and by a self-hosted env. `min_soak` / `require`: **enforced** by forge on a self-hosted env; on a hosted env once the control plane advertises `enforces-promotion-soak` |
| `required_gates` | **enforce**, requiring nothing until `names` names a check | naming a check is the opt-in | a promotion is refused unless it carries a gate of every name, each `passed` (`--gate name=e2e,status=passed`); see below | the control plane at promote, in the promotion's transaction; forge before the write for an env with no control plane | **enforced** by a control plane that advertises `enforces-promotion-checks` (added by hand to its advertisement, never by a forge pin bump), and by forge for a self-hosted env |
| `approval_hook` | **enforce**, once declared | declaring the hook is the opt-in | your approval system is asked approve / deny / pending before the promotion is written; anything but approve refuses, and a hook that times out or fails denies; `--yes` never answers for it; see below | as `required_gates`: a `url` asked by the control plane; a `url` or `argv` asked by forge for a self-hosted env | **enforced**, as `required_gates` |
| `license_gate` | none until declared; then **enforce** | declaring it is the opt-in | a promotion is refused `license_gate_blocked` / `_unscanned` when a shipping artifact's SBOM names a refused license or is missing (`deploy/delivery-policy/license-gate`) | forge before its promotion write for an env with no control plane; a control-plane env: the control plane at promote, in the promotion's transaction | **enforced by forge** for a self-hosted env; by a control plane that advertises `enforces-license-gate`, and forge refuses to declare it to one that does not |
| `error_budget` | none until declared; then **audit** | it can refuse a deploy | a spent SLO budget refuses `slo_budget_exhausted` / `slo_burning` / `slo_thin`, an unrecorded one `slo_status_stale` (exit 4), rollbacks excepted; `--slo-fix "<why>"` / `--override-error-budget "<why>"` get one promotion past it; `forge obs slo check <env>` is the verdict without promoting (`observability/slo`) | the control plane, at promote | **declared only** until it advertises `enforces-error-budget`; forge refuses `enforce` until then |
| `freeze` | none until declared; then **enforce** | windows opt in | weekly/dated windows (IANA zone): `deploy_frozen` (exit 4); rollbacks allowed by default; human override needs a reason (`deploy/delivery-policy/freeze`) | the control plane, at promote, with its own clock; forge, before its write, for an env with none | **enforced** on a self-hosted env (this machine's clock); on a hosted env once the control plane advertises `enforces-deploy-freeze`, refused in `enforce` until then |
| `dora` | rollback within 24h = failed change | current | definition, not a gate (`deploy/delivery-policy/dora`) | control plane | **recorded, not counted yet** |

The rule behind the defaults: **a control that cannot block a deploy and costs
you nothing defaults to `enforce`; a control that can refuse a deploy defaults to
`audit`**, and one line moves it to `enforce`. `audit` is the safe way to turn a
blocking control on: read its would-deny verdicts for a while, then enforce.
`signing` and `flux_verify` CAN block (a rollback to a release signed before
them), so they are `audit`.

**The exception: the release's own evidence.** `provenance_sbom` and `vuln_gate`
can refuse a self-hosted promotion and are `enforce` anyway: forge writes the SBOM
and scans it itself, as lint and tests gate a change. Both warn first (`deploy/delivery-policy/vuln-gate`);
`audit` is the per-env opt-out.

**Where the env delivers decides `signing` and `flux_verify`.** Unset, they are
`audit` for an env with `control_plane = forge.ControlPlane {}`, and **`off`** for
one without: nothing signs a self-hosted env's bundles with the org's key
(`forge env deploy` applies directly, or points the env's own Flux). A
self-hosted env may declare `audit` (it only records "unverifiable"); declaring
`enforce` for either, or an enforcing verifier with `signing` unset, is refused
at render — except `signing` with a `customer` or `keyless` key, which forge
enforces on the env's images itself, and `flux_verify` beside it on an
`applier = "flux"` env, whose bundles forge signs with that key and whose Flux
verifies them (`deploy/flux/self-hosted`). The platform also caps every
env at its own ceiling (`DELIVERY_SIGNING_MAX_MODE`, `audit` until it has signed
every rollback target), so `enforce` on a hosted env takes effect when the
platform raises it; until then the env runs as audit. Reliant Cloud's ceiling is
`enforce`.

### `health_gate`

Configuration, release-health verdicts, refusals, the incident override, and
the soak (`min_soak`) and "ran there" proof (`require = "ran"`):
`deploy/delivery-policy/health-gate`. `min_soak` and `require` are enforced
by forge on a self-hosted env, and on a hosted env once its control plane
advertises `enforces-promotion-soak`.

### `freeze`

Enforced by forge on a self-hosted env; on a hosted env once its control plane
advertises `enforces-deploy-freeze` (refused in `enforce` until then), where
`forge env freeze set|lift|show` act on the control plane's freezes. Windows,
ad-hoc freezes (`forge env freeze`), `--override-freeze`: `deploy/delivery-policy/freeze`.

### `required_gates`

Configuration, passing check results to a promotion, reserved names and refusals:
`deploy/delivery-policy/required-gates`. Any command as a gate: `deploy/gate-run`.

### `approval_hook`

Hook configuration, request/response contract, refusals and where it runs: `deploy/delivery-policy/approval-hook`.

### `vuln_gate`

The vulnerability gate over each release's SBOMs: its fields and defaults, who
judges it, when a control plane refuses, warn first and overrides:
`deploy/delivery-policy/vuln-gate`.

### `approvals`

**Not enforced yet**, head count or rules: Reliant Cloud does not advertise
`enforces-approvals`, and forge judges no approvals for an env with no control
plane. For an approval that blocks today, use `approval_hook`.

`required` counts distinct people, the requester included: `1` (the default)
is one-person approval, `2`..`5` the two-person rule with `approvers` or
`approver_roles`. The rules beyond a head count (`approver_roles`,
`requester_counts`, `expires`, `exempt_rollback`) are **declared only** until
the env's control plane advertises `enforces-approvals`. All of it:
`deploy/delivery-policy/approvals`.

### `signing`

Key models (`org_kms`, `customer`, `keyless`), credentials, CI tokens,
public Rekor disclosure, image signing and verification, and what a bundle
signature proves: load `deploy/delivery-policy/signing`.

## Combinations forge refuses

A control set to `enforce` over something that is never produced could never
pass, so it is refused at render, naming both:

| Declared | Why it is refused |
|---|---|
| `flux_verify`, `admission_verify` or `signed_promotions` = `enforce` with `signing` = `off` | nothing would carry a signature |
| `trusted_builder` = `enforce` with `provenance_sbom` = `off` | the builder is read from the provenance |
| `vuln_gate` = `enforce` with `provenance_sbom` = `off` | the gate scans the SBOM |
| `approval_hook` with both or neither of `url` and `argv`, an `http` url to a remote host, a url carrying credentials, or `timeout_seconds` outside 1..60 | the hook could not be asked safely |
| `required_gates` naming `health_gate`, `required_gates` or `approval_hook` | those are the ledger's own verdicts; the new controls use `@forge/` identities outside the caller gate-name syntax |
| `approvals.required` > 1 with no approvers or roles, fewer approvers than `required` and no roles, a duplicate, or mode `off` | nobody could satisfy it, or it would never apply |
| a bad freeze window, soak or approvals rule | see `deploy/delivery-policy/freeze`, `…/health-gate`, `…/approvals` |
| `signing.key = "customer"` without `key_ref`, `"keyless"` without an OIDC identity, or a field the chosen key model does not use | the declaration does not say whose signature to trust |
| `signing.control_plane_verifies` without a `control_plane`, with `key = "org_kms"`, or with a `customer` key and no `public_key` | nothing could verify what it opts in to |
| an exemption without a reason or with a date that is not `YYYY-MM-DD` | exemptions are time-boxed and justified |

`audit` over a missing prerequisite is allowed: it only records "unverifiable".
Turning `signing` off alone is accepted, because `flux_verify` defaults to
`audit` (or `off` without a control plane).

| Declared, with no `control_plane` | Why it is refused |
|---|---|
| `flux_verify` = `enforce`, unless the env declares `applier = "flux"` and signs with a `customer` or `keyless` key; `signing` = `enforce` with `key = "org_kms"` (the default) | only a control plane holds the org's key, so nothing else would sign the env's bundles |
| `admission_verify` or `signed_promotions` = `enforce` with `signing` unset | `signing` is `off` there, so nothing would carry a signature |

| Declared, WITH a `control_plane` | Why it is refused |
|---|---|
| `approval_hook.argv` | the control plane cannot run your command; use `url` |
| `required_gates` or `approval_hook` = `enforce`, to a control plane that does not advertise `enforces-promotion-checks` (refused by `forge env deploy`, not at render) | it would admit every promotion the policy refuses; use `audit` until the control plane is upgraded |
| `signing` = `enforce` with `key = "customer"` or `"keyless"`, to a control plane that does not advertise `enforces-image-signing` (refused by `forge env deploy`, not at render) | it would admit every promotion whose images do not verify; use `audit` until the control plane is upgraded |
| an enforcing `freeze`, soak (`min_soak` / `require`), approvals rule or `error_budget`, to a control plane that does not advertise `enforces-deploy-freeze` / `enforces-promotion-soak` / `enforces-approvals` / `enforces-error-budget` (refused by `forge env deploy`) | it would admit every promotion it refuses; use `audit` until the control plane is upgraded |
| `signing` = `enforce` with `key = "customer"` and no `public_key` | the control plane verifies with the key's public half and holds no KMS credentials; declare the PEM `cosign public-key --key <key_ref>` prints |

## Loosening a policy

Strengthening is immediate. A control plane that enforces the ratchet admits a
declaration that loosens the stored policy only from an org owner or admin,
signed in as themselves, with `--policy-change-reason "<why>"`; never a
pipeline. Load `deploy/delivery-policy/changes`.

## Not in this policy (mandatory for every env)

These protect other users of the platform and the platform itself, so they are not an env's choice and
there is no mode for them: per-binding apply identity, kubeconfig-ref binding,
narrowed controller impersonation, ledger and pointer integrity, ingest
validation (layout, file types, size, strict YAML, no kustomization files, and the
kinds the env's scope admits), head-of-line fairness, and the hub's PSA and
NetworkPolicy baseline. `bundle_kinds` can only narrow the ingest baseline, never
widen it.

## In the release shape

`forge env shape <env> --json` shows `shape.delivery_policy`, omitted when every
value is the default (a reader treats absence as the defaults, never "off").
Encoding, hashing and the Go types: `deploy/delivery-policy/shape`.
