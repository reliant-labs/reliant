---
name: deploy/delivery-policy/license-gate
description: `delivery_policy.license_gate = forge.LicensePolicy {…}` — refuse a self-hosted promotion when a package in what the release ships carries a license you do not accept: allow / deny lists of SPDX ids, go-licenses' forbidden/restricted categories by default, time-boxed `forge.LicenseExemption`s, audit vs enforce, the `license_gate_blocked` / `license_gate_unscanned` refusals, and why an env with a control plane cannot declare it yet. Use when a promotion is refused over a license, or to gate licenses the way vuln_gate gates vulnerabilities.
---

# The license gate

`license_gate` judges the licenses of what a release ships, from each shipping
artifact's SBOM (the one every cut records, `vuln`), at promote. Declaring it
is the opt-in; its mode then defaults to `enforce`.

```kcl
delivery_policy = forge.DeliveryPolicy {
    license_gate = forge.LicensePolicy {
        deny = ["AGPL-3.0", "SSPL-1.0"]                  # or allow = ["MIT", "Apache-2.0", ...]
        exemptions = [forge.LicenseExemption {
            package = "pkg:pypi/psycopg2", reason = "LGPL, dynamically linked, unmodified", expires = "2027-06-30"
        }]
    }
}
```

| Declared | A package refuses when its license is |
|---|---|
| `allow` (not empty) | not in `allow` (or in `deny`) |
| `deny` only | in `deny` |
| neither | forbidden by go-licenses' classification (AGPL, non-commercial Creative Commons, WTFPL, …); restricted (GPL, LGPL, MPL-like copyleft) **warns** |

- Names are SPDX ids, compared without case and without `-only` / `-or-later`.
  An expression passes when one choice does (`MIT OR GPL-3.0` passes a deny of
  GPL-3.0); `AND` needs every part.
- A license that is free text, not an SPDX id, cannot be judged against
  `allow`: it warns.
- A package whose SBOM records **no license** is counted
  (`unknown_license` on the gate) and never judged. Lockfile SBOMs often carry
  none; image and Go-binary SBOMs usually do.
- `package` in an exemption is a package name or a purl prefix. Past `expires`
  it exempts nothing.

## At promote

forge judges it for an env with **no control plane**, after `vuln_gate` and
before the approval hook, and records a gate named `license_gate` on the
promotion (mode, outcome, what blocks, what warns, the unknown count).

| Outcome | `enforce` | `audit` |
|---|---|---|
| a refused license | refused `license_gate_blocked` (exit 4), naming `artifact: package version (license)` | admitted; the gate says `AUDIT (would refuse)` |
| an artifact with no SBOM in the ledger | refused `license_gate_unscanned`: could not determine is never a pass | admitted, recorded |
| nothing refused | admitted; warnings printed | admitted |

There is no override flag: exempt the package, or set `mode = "audit"`.

An env that delivers through a **control plane** cannot declare it:
`forge.Bundle` refuses it at render, because no control plane judges it yet. Run
`forge security scan` in CI (`vuln/security-scan`) for the same judgement over
the source tree. `enforce` with `provenance_sbom = off` is refused: there would
be no SBOM to read.

## Next

- Every other control: `deploy/delivery-policy`.
- The SBOMs it reads: `vuln`.
