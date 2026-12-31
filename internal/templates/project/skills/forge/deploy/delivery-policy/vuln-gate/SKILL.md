---
name: deploy/delivery-policy/vuln-gate
description: `delivery_policy.vuln_gate = forge.VulnPolicy {…}` in depth — block and warn severities, KEV, fixable only, exemptions; who judges it (forge for an env with no control plane, a control plane that advertises `enforces-vuln-gate`), why only a recorded policy refuses on Reliant Cloud, the warn-first window and opting out, and getting a refused promotion through. Use when a promotion is refused `vuln_gate_blocked`, `vuln_gate_unscanned` or `sbom_missing`.
---

# The vulnerability gate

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
then; `packages`/`artifacts`/`locations` scope it (`vuln`; on a control plane a
scope needs `evaluates-scoped-vuln-exemptions`, which Reliant Cloud does not
advertise yet). `warn_severity` must not be stricter than `block_severity`, and a
gate that blocks nothing is refused.

**Who judges it.** The findings come from the SBOMs the release recorded (`vuln`).

- **No control plane**: forge judges before its own promotion write, beside
  `required_gates`. Under `enforce`, a blocking finding refuses the promotion
  `vuln_gate_blocked`, an artifact with no SBOM or scan (or a database older than 5
  days) `vuln_gate_unscanned`, and `provenance_sbom` over an artifact with no SBOM
  `sbom_missing`: all exit 4. Under `audit` they print "would block". Each check
  records a gate on the promotion.
- **A control plane**: the control plane scans the SBOM it is sent and its findings
  are the record; forge refuses nothing. It enforces once it advertises
  `enforces-vuln-gate` (`vulnerabilities.enforces_gate` in
  `forge env deploy <env> <version> --plan --json`); until then the declaration is
  intent.
- **On a control plane, only a recorded policy refuses.** A policy with every
  value at its default is left out of the shape (`forge env shape <env> --json`
  has no `delivery_policy`), and Reliant Cloud judges its `vuln_gate` and
  `provenance_sbom` as `audit`. So a `delivery_policy` that only spells out their
  `enforce` refuses nothing there. A policy with any non-default value records
  them too, at `enforce` unless declared otherwise. `forge env render`,
  `forge env deploy` and `forge lint` (`forge-delivery-policy-not-recorded`) warn
  about a block that is not recorded.
- A release cut by a forge older than v1.10.0 is never refused for lacking an SBOM.

**Warn first.** Both are graded through the lint rollout rows `vuln-gate` and
`sbom-required` (new in v1.14.0, gating from v1.15.0, `ci/lint-rollout`): below
v1.15.0, `enforce`, declared or default, is judged as `audit` and says `would block
(new in v1.14.0; gates from v1.15.0)`. For an env with no control plane,
`lint.rules: {vuln-gate: error}` gates now; a control plane does not read it.
**To opt out**, set both to `mode = "audit"`. Upgrading, and the database the cut
fetches: `migrations/v1.14.0/vuln-gate-default`, `vuln`.

**Getting past it.** Fix the advisory (`forge vuln patch`), accept it with `forge vuln
exempt prod CVE-2026-0001 --reason "..." --expires 2026-12-31`, or for one promotion
pass `--override-vuln-gate "<why>"` to `forge env deploy`, which records who and why.

**Going back to a release that already ran.** A control plane can let it in over a
check that would refuse it as a new release, and records what the check found. When
it found no answer (never scanned, say), its gate is `skipped`: `forge ci run
<run-id>` still passes with exit 0, and names it (`Verdict: PASSED, 1 check not
determined`; `undetermined` in `--json`). `forge ci run <run-id> --strict` exits 1
on such a run.

## Next

- Every other control: `deploy/delivery-policy`.
- The SBOMs, scans and every `forge vuln` verb: `vuln`.
