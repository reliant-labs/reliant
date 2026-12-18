---
name: deploy/delivery-policy
description: What an env's releases must prove before they ship — `forge.DeliveryPolicy`, the per-env controls (trusted builder, signing (bundles by the control plane; images by forge, with your own KMS key or keyless Sigstore), provenance/SBOM, Flux verification, admission verification, signed promotions, vulnerability gate, bundle kinds, approvals and their rules, the promotion health gate and its soak, deploy freezes, required gates, the approval hook, DORA), their off/audit/enforce modes and defaults (signing and flux_verify depend on whether the env has a control plane), what bundle signing proves, what is mandatory and NOT in the policy, and which controls are recorded but not enforced yet.
---

# Delivery policy

`Bundle.delivery_policy` declares per-env release requirements: builder, signatures,
no blocking vulnerabilities and enough approvals. forge **validates and records
these declarations in the release shape**. The control plane enforces them; forge
enforces the controls it can (below): `vuln_gate`, `provenance_sbom`, `license_gate`
and image `signing` with your own key for an env with no control plane, and
`required_gates` and `approval_hook` wherever the ledger lives.

```kcl
delivery_policy = forge.DeliveryPolicy {
    trusted_builder   = forge.TrustedBuilder {mode = "enforce", builders = ["cloudbuild:acme-prod/delivery"]}
    admission_verify  = forge.Control {mode = "enforce"}
    signed_promotions = forge.Control {mode = "enforce"}
    vuln_gate         = forge.VulnPolicy {mode = "enforce"}      # the default: KEV + fixable criticals block
    approvals         = forge.Approvals {mode = "enforce"}       # one person
}
```

Unset uses defaults. Name only changed controls.
The SBOMs and scans behind `vuln_gate` and `provenance_sbom`, and every `forge vuln` verb: `vuln`.

## Modes

| Mode | Means |
|---|---|
| `off` | the control does nothing |
| `audit` | records the verdict and alerts; **never blocks** |
| `enforce` | blocks |

## The controls, their defaults, and where each is enforced

**`signing`, `flux_verify` and `health_gate` are live on a control plane,
`required_gates` and `approval_hook` are enforced wherever the env's ledger
lives, image `signing` with a `customer` or `keyless` key is enforced
wherever the env's ledger lives (forge without a control plane; with one, a
control plane that advertises `enforces-image-signing`, once the env opts in
with `control_plane_verifies = True`), and `vuln_gate` and
`provenance_sbom` (warn first: below) are enforced by forge for an env with no
control plane. The rest are recorded, not enforced
yet.** forge validates and records every control. For the recorded ones the
enforcement points are control-plane work that has not landed: a control set to
`enforce` is a **declaration of intent**, in the shape and the ledger, and
nothing refuses a release because of it. The last column says which task makes
it real.

Only an env with a control plane gets its **bundles** signed (by the platform).
Any env gets its **images** signed when `signing` names your own key
(`customer` or `keyless`): the cut signs and attests each image it pushed
(cosign, SLSA provenance), and the promote verifies them — forge's for an env
with no control plane, the control plane's (from the registry, no client can
skip it) for one with it that sets `signing.control_plane_verifies = True`.
Without that opt-in a control-plane env's `customer`/`keyless` control is
recorded only, as before the opt-in existed (deprecated; forge warns). Load
`deploy/delivery-policy/signing`.

| Control | Default | Why that default | `enforce` does | Enforced by | Status |
|---|---|---|---|---|---|
| `signing` | **audit** with a control plane; **off** without one | the platform signs every recorded bundle for you; enforcing it refuses a rollback to a release recorded before signing, so an env opts in | Promote refuses a bundle without a published, verified signature by the org's key (`key = "org_kms"`: a per-org OpenBao transit key the control plane holds). `audit` signs, verifies server-side, records the verdict and alerts, never blocks | control-plane delivery signer + publisher (bundles); forge at the cut (images, `customer`/`keyless`), and at the promote: forge before its promotion write (no control plane), the control plane in its promotion transaction (with one) | **bundles: enforced** (control plane). **Images: signed by forge, enforced** with their SLSA provenance (`signature_missing` / `signature_invalid` / `provenance_missing` / `provenance_invalid`, and on a control plane `signature_unverified`) by forge on a self-hosted env and by a control plane that advertises `enforces-image-signing` |
| `provenance_sbom` | **enforce** | secure by default: every cut writes one. Warn first (below) | every artifact a release ships has an SBOM (`vuln` skill); a self-hosted promotion of a release that lacks one is refused `sbom_missing`; SLSA provenance is attested beside an image forge signs (`signing`), not verified yet | forge, before its promotion write, for an env with no control plane (rollout row `sbom-required`); provenance: forge F15, control-plane C13 | **SBOM half: enforced by forge** for a self-hosted env (warn first); a control-plane env: the control plane's, not yet. **Provenance half: recorded, not enforced yet** |
| `flux_verify` | **audit** with a control plane; **off** without one | as `signing` | the converger writes `OCIRepository.spec.verify` (cosign, the org's public keys in the hub Secret `delivery-signing-keys`), so the hub applies only what the control plane signed; Promote refuses an unverified bundle. `audit` records the verdict and alerts, writes no `spec.verify`. On an `applier = "flux"` env signing with a `customer` or `keyless` key, forge's deploy signs the bundle it publishes and writes the env's own `spec.verify` (`deploy/flux/self-hosted`) | control-plane converger; forge's deploy and the env's Flux (`applier = "flux"`) | **enforced** (control plane; self-hosted Flux with your own key) |
| `trusted_builder` | **audit** | enforcing refuses an artifact built on a laptop or an unlisted CI, so it can block a deploy | RecordBundle refuses a bundle whose provenance names a builder or repo not allowed; the registry issues push tokens to builder identities only | forge F14 (`--builder`); control-plane C14 | recorded, not enforced yet |
| `admission_verify` | **audit** | a pod without a valid signature cannot start; turning this on before every running image is signed takes the env down | the env's namespaces are opted in to Sigstore policy-controller; unsigned images are denied (`audit`: warn only) | forge F17 (policy render); control-plane C15 | recorded, not enforced yet |
| `signed_promotions` | **audit** | the converger refuses an unsigned or replayed promotion; a signing outage then blocks every deploy | a promotion is an in-toto statement signed by the org's pipeline identity; the converger and a webhook verify it, including `previous_digest` | forge F18; control-plane C13, C16 | recorded, not enforced yet |
| `vuln_gate` | **enforce**; **audit** when `provenance_sbom` is `off` and no mode is declared | a release must prove it ships no known KEV or fixable critical, as it must pass lint and tests; no SBOM, nothing to scan. Warn first (below) | grype over the release's SBOMs, judged by the rule below: a KEV-listed advisory or a fixable critical blocks; unscanned is never a pass. Self-hosted: refused `vuln_gate_blocked` / `vuln_gate_unscanned` (exit 4) | forge, before its promotion write, for an env with no control plane (rollout row `vuln-gate`); a control-plane env: the control plane scans the SBOM it is sent and judges at promote, once it advertises `enforces-vuln-gate` | **enforced by forge** for a self-hosted env (warn first); a control-plane env: the control plane's, not yet |
| `bundle_kinds` | **audit** | a narrowing can reject a bundle that built yesterday | narrows the kinds a bundle may carry for this env (`allow` / `deny`), on top of the mandatory ingest baseline; empty lists narrow nothing | control-plane C19 (ingest) | recorded, not enforced yet |
| `approvals` | **audit** | `enforce` makes every promotion wait for a person | a promotion stays pending until `required` distinct people approve; `--yes` cannot bypass it; rules: `approver_roles`, `requester_counts` (four eyes), `expires`, `exempt_rollback` (`deploy/delivery-policy/approvals`) | control-plane C12 | recorded, not enforced yet; the rules are **declared only** until the control plane advertises `enforces-approvals` |
| `health_gate` | **enforce**, gating nothing until `after` names an env | the order is declared, never inferred: declaring `after` is the opt-in | a promotion of release R is refused until every env in `after` holds a PASS release-health verdict for R; see `deploy/delivery-policy/health-gate`; `min_soak` and `require = "ran"` | the control plane, at promote, in the promotion's transaction | **enforced** by a control plane that advertises `shape-health-gate`; recorded only by one that does not, and by a self-hosted env. `min_soak` / `require`: **enforced** by forge on a self-hosted env; on a hosted env once the control plane advertises `enforces-promotion-soak` |
| `required_gates` | **enforce**, requiring nothing until `names` names a check | naming a check is the opt-in | a promotion is refused unless it carries a gate of every name, each `passed` (`--gate name=e2e,status=passed`); see below | the control plane at promote, in the promotion's transaction; forge before the write for an env with no control plane | **enforced** by a control plane that advertises `enforces-promotion-checks` (added by hand to its advertisement, never by a forge pin bump), and by forge for a self-hosted env |
| `approval_hook` | **enforce**, once declared | declaring the hook is the opt-in | your approval system is asked approve / deny / pending before the promotion is written; anything but approve refuses, and a hook that times out or fails denies; `--yes` never answers for it; see below | as `required_gates`: a `url` asked by the control plane; a `url` or `argv` asked by forge for a self-hosted env | **enforced**, as `required_gates` |
| `license_gate` | none until declared; then **enforce** | declaring it is the opt-in | a promotion is refused `license_gate_blocked` / `_unscanned` when a shipping artifact's SBOM names a refused license or is missing (`deploy/delivery-policy/license-gate`) | forge before its promotion write for an env with no control plane; a control-plane env: the control plane at promote, in the promotion's transaction | **enforced by forge** for a self-hosted env; by a control plane that advertises `enforces-license-gate`, and forge refuses to declare it to one that does not |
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
and scans it itself, as lint and tests gate a change. Both warn first (below);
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
platform raises it; until then the env runs as audit.

### `health_gate`

Configuration, release-health verdicts, refusals, the incident override, and
the soak (`min_soak`) and "ran there" proof (`require = "ran"`):
`deploy/delivery-policy/health-gate`. `min_soak` and `require` are enforced
by forge on a self-hosted env, and on a hosted env once its control plane
advertises `enforces-promotion-soak`.

### `freeze`

Enforced by forge on a self-hosted env; on a hosted env once its control plane
advertises `enforces-deploy-freeze` (refused in `enforce` until then). Windows,
ad-hoc freezes (`forge env freeze`), `--override-freeze`: `deploy/delivery-policy/freeze`.

### `required_gates`

```kcl
delivery_policy = forge.DeliveryPolicy {
    required_gates = forge.RequiredGates {names = ["e2e", "security-scan"]}   # mode defaults to "enforce"
}
```

The pipeline runs its checks and hands their results to the promote:

```bash
forge env deploy prod "$VERSION" --yes \
  --gate name=e2e,status=passed --gate scan.json   # scan.json: a check's JSON verdict document
```

| the promotion carries | refusal (exit) |
|---|---|
| every named gate, each `passed` | admitted; a `required_gates` gate is recorded on the promotion |
| a named gate `failed`, `error` or `skipped` | `required_gate_failed` (1) |
| no gate of a name | `required_gate_missing` (4) |

Every gate of a name must be `passed`: a failing run beside a passing one is a
failure on the record the promotion freezes. `audit` admits and records what
enforce would refuse. The names `health_gate`, `required_gates` and
`approval_hook` are the ledger's own and cannot be required or supplied.

Any command as a gate: `deploy/gate-run`.

### `approval_hook`

Hook configuration, request/response contract, refusals and where it runs: `deploy/delivery-policy/approval-hook`.

### `vuln_gate`

```kcl
vuln_gate = forge.VulnPolicy {
    mode = "enforce"
    block_severity = "critical"   # none | low | medium | high | critical     (default critical)
    warn_severity  = "high"       # warn on findings at/above this that do not block (default high)
    block_kev      = True         # always block CISA KEV-listed advisories    (default True)
    fixable_only   = True         # severity blocks only when a fix exists     (default True)
    exemptions = [forge.VulnExemption {id = "CVE-2026-0001", reason = "unreachable: parser never called", expires = "2026-12-31"}]
}
```

The defaults are the prod-tier policy: block KEV-listed and fixable-critical
findings, warn on the rest. An exemption (the vocabulary of
`ci.vuln_scan.exemptions`) carries a reason and an expiry date and stops applying
then; `packages`/`artifacts`/`locations` scope it (`vuln`). `warn_severity` must
not be stricter than `block_severity`, and a gate that blocks nothing is refused.

**Who judges it.** The findings come from the SBOMs the release recorded (`vuln`).

- **No control plane**: forge judges before its own promotion write, beside
  `required_gates`. Under `enforce`, a blocking finding refuses the promotion
  `vuln_gate_blocked`, an artifact with no SBOM or scan (or a database older than 5
  days) `vuln_gate_unscanned`, and `provenance_sbom` over an artifact with no SBOM
  `sbom_missing`: all exit 4. Under `audit` they print "would block". Each check
  records a gate on the promotion.
- **A control plane**: the control plane scans the SBOM it is sent and its findings
  are the record; forge refuses nothing. It enforces once it advertises
  `enforces-vuln-gate`; until then the declaration is intent.
- A release cut by a forge older than v1.10.0 is never refused for lacking an SBOM.

**Warn first.** Both are graded through the lint rollout rows `vuln-gate` and
`sbom-required` (new in v1.14.0, gating from v1.15.0, `ci/lint-rollout`): below
v1.15.0, `enforce`, declared or default, is judged as `audit` and says `would block
(new in v1.14.0; gates from v1.15.0)`. `lint.rules: {vuln-gate: error}` gates now.
**To opt out**, set both to `mode = "audit"`. Upgrading, and the database the cut
fetches: `migrations/v1.14.0/vuln-gate-default`, `vuln`.

**Getting past it.** Fix the advisory (`forge vuln patch`), accept it with `forge vuln
exempt prod CVE-2026-0001 --reason "..." --expires 2026-12-31`, or for one promotion
pass `--override-vuln-gate "<why>"` to `forge env deploy`, which records who and why.

### `approvals`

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
| an enforcing `freeze`, soak (`min_soak` / `require`) or approvals rule, to a control plane that does not advertise `enforces-deploy-freeze` / `enforces-promotion-soak` / `enforces-approvals` (refused by `forge env deploy`) | it would admit every promotion it refuses; use `audit` until the control plane is upgraded |
| `signing` = `enforce` with `key = "customer"` and no `public_key` | the control plane verifies with the key's public half and holds no KMS credentials; declare the PEM `cosign public-key --key <key_ref>` prints |

## Not in this policy (mandatory for every env)

These protect other users of the platform and the platform itself, so they are not an env's choice and
there is no mode for them: per-binding apply identity, kubeconfig-ref binding,
narrowed controller impersonation, ledger and pointer integrity, ingest
validation (layout, file types, size, strict YAML, no kustomization files, and the
kinds the env's scope admits), head-of-line fairness, and the hub's PSA and
NetworkPolicy baseline. `bundle_kinds` can only narrow the ingest baseline, never
widen it.

## In the release shape

`forge env shape <env> --json` shows `shape.delivery_policy`, every control spelled
out with lists sorted. The field is **omitted when every value is the default**,
so an env that declares nothing, and one that spells the defaults out, record the
same shape and hash the same; a reader treats absence as "the defaults", never as
"off". Any non-default value records the whole policy. It rides in the bundle's
config blob, so the policy is bound to the bundle digest it was built into.

The Go type is `release.ShapeDeliveryPolicy`; `release.DefaultDeliveryPolicy()`
is the default a reader resolves absence to (the control-plane default, since the
control plane is the reader), and a test pins it to the KCL defaults.
`release.DefaultSelfHostedDeliveryPolicy()` is the no-control-plane default
(`signing` and `flux_verify` off); a self-hosted env that declares
`forge.DeliveryPolicy {}` records it, so its shape says plainly that nothing is
signed unless it names a key. More on encoding and hashing:
`deploy/delivery-policy/shape`.
