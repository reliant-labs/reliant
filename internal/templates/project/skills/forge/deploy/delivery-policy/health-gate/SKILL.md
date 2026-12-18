---
name: deploy/delivery-policy/health-gate
description: Configure delivery_policy.health_gate — require a release to prove good in upstream envs before promotion, interpret release-health refusals, record an incident override, and declare a soak (min_soak) or a ran-only proof (require). Use when staging must pass before prod deploys.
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

## Soak and "ran there" (declared only for now)

```kcl
health_gate = forge.HealthGate {after = ["staging"], min_soak = "1h"}    # R live in staging for 1h, and proved good
health_gate = forge.HealthGate {after = ["qa"], require = "ran"}          # R applied in qa and not judged FAIL
```

- `min_soak` (a duration, `30m` to `720h`): R must also have been live in
  EVERY env in `after` for at least this long, counted from its promotion
  there being applied. Unset, the verdict window is the only soak. A refusal
  while it soaks is `promotion_soak_pending` (exit 4): waiting fixes it.
- `require`: `"healthy"` (the default, the PASS verdict above) or `"ran"` (R
  was applied there and not judged FAIL), for a low-traffic hop whose verdict
  comes out INCONCLUSIVE.
- Both need `after`.

**They are declared only, and enforced by nothing yet.** A control plane
judges them once it advertises `enforces-promotion-soak`. Until then
`forge env deploy` refuses a gate in `enforce` that declares either (use
`audit`, or leave them out), and an `audit` gate records them without effect.
On an env with no control plane they are recorded only, as the gate itself
is.
