---
name: deploy/delivery-policy/health-gate
description: Configure delivery_policy.health_gate — require a release to prove good in upstream envs before promotion, interpret release-health refusals, and record an incident override. Use when staging must pass before prod deploys.
---

# The promotion health gate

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
