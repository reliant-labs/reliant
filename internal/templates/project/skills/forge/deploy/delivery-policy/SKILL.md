---
name: deploy/delivery-policy
description: What an env's releases must prove before they ship — `forge.DeliveryPolicy`, the per-env controls (trusted builder, signing (bundles by the control plane; images by forge, with your own KMS key or keyless Sigstore), provenance/SBOM, Flux verification, admission verification, signed promotions, vulnerability gate, bundle kinds, approvals, the promotion health gate, required gates, the approval hook), their off/audit/enforce modes and defaults (signing and flux_verify depend on whether the env has a control plane), what bundle signing proves, what is mandatory and NOT in the policy, and which controls are recorded but not enforced yet.
---

# Delivery policy

`Bundle.delivery_policy` declares, per env, what a release must prove before it
ships: who built it, that it is signed, that it has no blocking vulnerabilities,
that enough people approved it. forge **validates the declaration and records it
in the release shape**. The control plane enforces it, and forge itself enforces
the controls it can (below): `vuln_gate`, `provenance_sbom`, `license_gate` and image
`signing` with your own key for an env with no control plane, `required_gates` and
`approval_hook` wherever the ledger lives.

```kcl
delivery_policy = forge.DeliveryPolicy {
    trusted_builder   = forge.TrustedBuilder {mode = "enforce", builders = ["cloudbuild:acme-prod/delivery"]}
    admission_verify  = forge.Control {mode = "enforce"}
    signed_promotions = forge.Control {mode = "enforce"}
    vuln_gate         = forge.VulnPolicy {mode = "enforce"}      # the default: KEV + fixable criticals block
    approvals         = forge.Approvals {mode = "enforce"}       # one person
}
```

Unset is valid: every control is at its default. Name only what you change.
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
lives, and `vuln_gate`, `provenance_sbom` (warn first: below) and image
`signing` with a `customer` or `keyless` key are enforced by forge for an env
with no control plane. The rest are recorded, not enforced
yet.** forge validates and records every control. For the recorded ones the
enforcement points are control-plane work that has not landed: a control set to
`enforce` is a **declaration of intent**, in the shape and the ledger, and
nothing refuses a release because of it. The last column says which task makes
it real.

Only an env with a control plane gets its **bundles** signed (by the platform).
An env with no control plane gets its **images** signed when `signing` names your
own key (`customer` or `keyless`): the cut signs and attests each image it pushed
(cosign, SLSA provenance), and the promote verifies them. Load
`deploy/delivery-policy/signing`.

| Control | Default | Why that default | `enforce` does | Enforced by | Status |
|---|---|---|---|---|---|
| `signing` | **audit** with a control plane; **off** without one | the platform signs every recorded bundle for you; enforcing it refuses a rollback to a release recorded before signing, so an env opts in | Promote refuses a bundle without a published, verified signature by the org's key (`key = "org_kms"`: a per-org OpenBao transit key the control plane holds). `audit` signs, verifies server-side, records the verdict and alerts, never blocks | control-plane delivery signer + publisher (bundles); forge, at the cut and before its promotion write (images, `customer`/`keyless`, no control plane) | **bundles: enforced** (control plane). **Images: signed and enforced by forge** on a self-hosted env (`signature_missing` / `signature_invalid`); `customer`/`keyless` with a control plane: not yet |
| `provenance_sbom` | **enforce** | secure by default: every cut writes one. Warn first (below) | every artifact a release ships has an SBOM (`vuln` skill); a self-hosted promotion of a release that lacks one is refused `sbom_missing`; SLSA provenance is attested beside an image forge signs (`signing`), not verified yet | forge, before its promotion write, for an env with no control plane (rollout row `sbom-required`); provenance: forge F15, control-plane C13 | **SBOM half: enforced by forge** for a self-hosted env (warn first); a control-plane env: the control plane's, not yet. **Provenance half: recorded, not enforced yet** |
| `flux_verify` | **audit** with a control plane; **off** without one | as `signing` | the converger writes `OCIRepository.spec.verify` (cosign, the org's public keys in the hub Secret `delivery-signing-keys`), so the hub applies only what the control plane signed; Promote refuses an unverified bundle. `audit` records the verdict and alerts, writes no `spec.verify` | control-plane converger | **enforced** (control plane) |
| `trusted_builder` | **audit** | enforcing refuses an artifact built on a laptop or an unlisted CI, so it can block a deploy | RecordBundle refuses a bundle whose provenance names a builder or repo not allowed; the registry issues push tokens to builder identities only | forge F14 (`--builder`); control-plane C14 | recorded, not enforced yet |
| `admission_verify` | **audit** | a pod without a valid signature cannot start; turning this on before every running image is signed takes the env down | the env's namespaces are opted in to Sigstore policy-controller; unsigned images are denied (`audit`: warn only) | forge F17 (policy render); control-plane C15 | recorded, not enforced yet |
| `signed_promotions` | **audit** | the converger refuses an unsigned or replayed promotion; a signing outage then blocks every deploy | a promotion is an in-toto statement signed by the org's pipeline identity; the converger and a webhook verify it, including `previous_digest` | forge F18; control-plane C13, C16 | recorded, not enforced yet |
| `vuln_gate` | **enforce**; **audit** when `provenance_sbom` is `off` and no mode is declared | a release must prove it ships no known KEV or fixable critical, as it must pass lint and tests; no SBOM, nothing to scan. Warn first (below) | grype over the release's SBOMs, judged by the rule below: a KEV-listed advisory or a fixable critical blocks; unscanned is never a pass. Self-hosted: refused `vuln_gate_blocked` / `vuln_gate_unscanned` (exit 4) | forge, before its promotion write, for an env with no control plane (rollout row `vuln-gate`); a control-plane env: the control plane scans the SBOM it is sent and judges at promote, once it advertises `enforces-vuln-gate` | **enforced by forge** for a self-hosted env (warn first); a control-plane env: the control plane's, not yet |
| `bundle_kinds` | **audit** | a narrowing can reject a bundle that built yesterday | narrows the kinds a bundle may carry for this env (`allow` / `deny`), on top of the mandatory ingest baseline; empty lists narrow nothing | control-plane C19 (ingest) | recorded, not enforced yet |
| `approvals` | **audit** | `enforce` makes every promotion wait for a person | a promotion stays pending until `required` distinct people approve; `--yes` cannot bypass it | control-plane C12 | recorded, not enforced yet |
| `health_gate` | **enforce**, gating nothing until `after` names an env | the order is declared, never inferred: declaring `after` is the opt-in | a promotion of release R is refused until every env in `after` holds a PASS release-health verdict for R; see below | the control plane, at promote, in the promotion's transaction | **enforced** by a control plane that advertises `shape-health-gate`; recorded only by one that does not, and by a self-hosted env |
| `required_gates` | **enforce**, requiring nothing until `names` names a check | naming a check is the opt-in | a promotion is refused unless it carries a gate of every name, each `passed` (`--gate name=e2e,status=passed`); see below | the control plane at promote, in the promotion's transaction; forge before the write for an env with no control plane | **enforced** by a control plane that advertises `enforces-promotion-checks` (added by hand to its advertisement, never by a forge pin bump), and by forge for a self-hosted env |
| `approval_hook` | **enforce**, once declared | declaring the hook is the opt-in | your approval system is asked approve / deny / pending before the promotion is written; anything but approve refuses, and a hook that times out or fails denies; `--yes` never answers for it; see below | as `required_gates`: a `url` asked by the control plane; a `url` or `argv` asked by forge for a self-hosted env | **enforced**, as `required_gates` |
| `license_gate` | none until declared; then **enforce** | declaring it is the opt-in | a promotion is refused `license_gate_blocked` / `_unscanned` when a shipping artifact's SBOM names a refused license or is missing (`deploy/delivery-policy/license-gate`) | forge before its promotion write for an env with no control plane; a control-plane env: the control plane at promote, in the promotion's transaction | **enforced by forge** for a self-hosted env; by a control plane that advertises `enforces-license-gate`, and forge refuses to declare it to one that does not |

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
one without: nothing signs a self-hosted env's bundles yet (`forge env deploy`
applies directly). A self-hosted env may declare `audit` (it only records
"unverifiable"); declaring `enforce` for either, or an enforcing verifier with
`signing` unset, is refused at render — except `signing` with a `customer` or
`keyless` key, which forge enforces on the env's images itself. The platform also caps every
env at its own ceiling (`DELIVERY_SIGNING_MAX_MODE`, `audit` until it has signed
every rollback target), so `enforce` on a hosted env takes effect when the
platform raises it; until then the env runs as audit.

### `health_gate`

```kcl
# deploy/kcl/prod/main.k
delivery_policy = forge.DeliveryPolicy {
    health_gate = forge.HealthGate {after = ["staging"]}     # mode defaults to "enforce"
}
```

prod takes release R only once staging has **proved R good**: the control plane
holds a release-health verdict of PASS for staging's newest promotion of R. The
verdict is the control plane's own — its release-health evaluator judges every
promotion once the window closes (`release_health.window`, 15m by default, plus
~2m to settle), with the rule `forge obs check` applies — so a client cannot
skip it or supply it. The check runs inside the promotion's transaction.

| staging's verdict for R | `obs check` exit | prod promote | reason (exit) |
|---|---|---|---|
| PASS | 0 | admitted; a `health_gate` gate is recorded on the promotion | — |
| FAIL | 1 | refused | `health_gate_regressed` (1) |
| INCONCLUSIVE, or R never ran on staging | 2 | refused | `health_gate_unproven` (4) |
| not judged yet | 8 | refused | `health_gate_pending` (4): `forge obs check staging --release R --wait`, then retry |

- A release prod itself already ran with a PASS is admitted without staging: a
  rollback needs no detour.
- `audit` admits and records what `enforce` would have refused.
- **The incident override**: `forge env deploy prod R --override-health-gate
  "<why>"`. It overrides this gate only, and the promotion's `health_gate` gate
  records it: who, why, and what staging showed. (On the wire it is the
  acknowledged code `health_gate` plus the note; the flag spells both.)
- `after` may name several envs; each must have proved R. An env not in this
  project's control plane, or a local one, never proves anything.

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

Plug in your own approval system: a change board, a ticketing workflow, a
Slack bot, a script.

```kcl
approval_hook = forge.ApprovalHook {url = "https://approvals.acme.dev/forge"}   # timeout_seconds = 10
approval_hook = forge.ApprovalHook {argv = ["./scripts/approve.sh"]}            # an env with no control plane
```

Before the promotion is written, the hook is sent a `forge.approval-request/v1`
document — `env`, `release`, `from_env`, `commit`, `promoter`, the promotion's
`gates` (including the `required_gates` verdict) and `note` — as the POST body
of a `url` or the stdin of an `argv`, and answers:

```json
{"decision": "approve", "reason": "CAB-1234 approved", "url": "https://approvals.acme.dev/r/1234"}
```

(the response body, or the command's stdout; an `argv` that exits 0 with no
output approves, and one that exits non-zero denies with its stderr as the reason).

| the hook | refusal (exit) |
|---|---|
| `approve` | admitted; an `approval_hook` gate is recorded with the answer and its url |
| `deny` | `approval_denied` (4) |
| `pending` | `approval_pending` (4): approve it in your system, then retry the same command |
| times out (`timeout_seconds`, 1..60), fails, answers non-2xx or unreadable | `approval_denied` (4): it fails closed |

An approval that takes a person longer than a request should answer `pending`
and let the pipeline retry. `--yes` never answers for the hook, and there is no
override flag: the hook IS the approval. `audit` asks, records and admits.

**Where it runs.** For an env with a control plane, the control plane asks the
`url` (https, on the public internet; redirects are not followed) before its
promotion transaction, and the transaction refuses a promotion the hook did not
approve, so no client can skip it. `argv` is refused at render there: an answer
collected on a laptop is one a caller could skip. For an env with no control
plane the ledger is forge's, so forge asks, before its write. A run that writes
nothing (`--plan`, `--plan-only`, `--dry-run`) does not ask.

The request is not signed yet: treat it as a question, and decide from your own
system's state, not from anything the request claims.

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

`required` counts distinct people, the requester included.

- `required = 1` (the default): **one-person approval.** The requester's own
  authorization is the approval. This is what a single-owner org wants, and what
  Reliant's own prod uses.
- `required = 2` (up to 5): the **two-person rule.** It needs `approvers`: the
  org members who may approve, at least `required` of them. Declaring it with no
  approvers (or fewer than `required`) is refused at render, because nobody could
  ever satisfy it.

### `signing`

`key = "org_kms"` (default): the control plane's per-org key, signing bundles.
`"customer"`: a KMS key you hold (`key_ref`). `"keyless"`: public Sigstore, for
the OIDC identity `oidc_issuer` / `oidc_subject` name. On an env with no control
plane, forge signs, attests and verifies the env's images with `customer` or
`keyless`. **Public Rekor records your image digests, repo names and signer
identities** (keyless only). Key models, credentials, CI tokens, what is
recorded and what a bundle signature proves: `deploy/delivery-policy/signing`.

## Combinations forge refuses

A control set to `enforce` over something that is never produced could never
pass, so it is refused at render, naming both:

| Declared | Why it is refused |
|---|---|
| `flux_verify`, `admission_verify` or `signed_promotions` = `enforce` with `signing` = `off` | nothing would carry a signature |
| `trusted_builder` = `enforce` with `provenance_sbom` = `off` | the builder is read from the provenance |
| `vuln_gate` = `enforce` with `provenance_sbom` = `off` | the gate scans the SBOM |
| `approval_hook` with both or neither of `url` and `argv`, an `http` url to a remote host, a url carrying credentials, or `timeout_seconds` outside 1..60 | the hook could not be asked safely |
| `required_gates` naming `health_gate`, `required_gates` or `approval_hook` | those are the ledger's own verdicts |
| `approvals.required` > 1 with no approvers, fewer than `required`, a duplicate, or mode `off` | nobody could satisfy it, or it would never apply |
| `signing.key = "customer"` without `key_ref`, `"keyless"` without an OIDC identity, or a field the chosen key model does not use | the declaration does not say whose signature to trust |
| an exemption without a reason or with a date that is not `YYYY-MM-DD` | exemptions are time-boxed and justified |

`audit` over a missing prerequisite is allowed: it only records "unverifiable".
Turning `signing` off alone is accepted, because `flux_verify` defaults to
`audit` (or `off` without a control plane).

| Declared, with no `control_plane` | Why it is refused |
|---|---|
| `flux_verify` = `enforce`, or `signing` = `enforce` with `key = "org_kms"` (the default) | nothing signs a self-hosted env's bundles yet, and only a control plane holds the org's key |
| `admission_verify` or `signed_promotions` = `enforce` with `signing` unset | `signing` is `off` there, so nothing would carry a signature |

| Declared, WITH a `control_plane` | Why it is refused |
|---|---|
| `approval_hook.argv` | the control plane cannot run your command; use `url` |
| `required_gates` or `approval_hook` = `enforce`, to a control plane that does not advertise `enforces-promotion-checks` (refused by `forge env deploy`, not at render) | it would admit every promotion the policy refuses; use `audit` until the control plane is upgraded |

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
