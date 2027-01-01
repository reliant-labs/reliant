---
name: deploy/delivery-policy/freeze
description: `delivery_policy.freeze = forge.Freeze {…}` and `forge env freeze set|lift|show` — deploy freezes per env: weekly or dated `forge.FreezeWindow`s in an IANA time zone plus ad-hoc freezes with a reason, inside which a promotion is refused `deploy_frozen` (exit 4), rollbacks admitted by default, a person's recorded `--override-freeze` (`override` = reason | approval | none), audit vs enforce, and what forge refuses. Enforced by forge on a self-hosted env; on a hosted env once its control plane advertises `enforces-deploy-freeze`. Use to stop weekend, holiday or incident deploys to prod.
---

# Deploy freezes

**Where it is enforced.** On an env with **no control plane** (forge promotes
it itself: host, compose, a cluster you run), forge judges every freeze
before it writes the promotion, on this machine's clock, and keeps ad-hoc
freezes in this machine's ledger beside the rollback floors. That is a guard
rail for the people deploying from it, not a boundary: whoever controls the
clock, the ledger directory or the KCL controls the freeze. On an env **with a
control plane** that advertises `enforces-deploy-freeze`, the control plane is
the boundary: it holds the ad-hoc freezes and judges every freeze, declared and
ad hoc, with its own clock in the promotion's transaction. `forge env freeze
set|lift|show` then read and change its freezes, and `--override-freeze` travels
to it with the promote. A control plane that does not advertise it holds no
freezes and enforces none: forge refuses to declare `enforce` to it, `audit` is
recorded and refuses nothing, `freeze show` says so, and `freeze set|lift` and
`--override-freeze` refuse naming the capability (exit 1) rather than send
something it would discard.

```kcl
delivery_policy = forge.DeliveryPolicy {
    freeze = forge.Freeze {
        windows = [
            forge.FreezeWindow {name = "weekend", weekly_start = "Fri 15:00", weekly_end = "Mon 09:00", timezone = "America/New_York", reason = "no weekend deploys"}
            forge.FreezeWindow {name = "holidays", start = "2026-12-20", end = "2027-01-03", reason = "year-end freeze"}
        ]
        # mode = "enforce", allow_rollback = True, override = "reason": the defaults
    }
}
```

- **A window** is weekly (`weekly_start` + `weekly_end`, a weekday and a time;
  the end may wrap into the next week) or dated (`start` + `end`,
  `YYYY-MM-DD` or `YYYY-MM-DDTHH:MM`, `[start, end)`, at most 31 days: a freeze
  with no end is the `PINNED` reconcile policy). Times are wall-clock in
  `timezone`, an IANA zone (default `UTC`), so DST follows the zone; forge
  checks the zone exists at render. `reason` is required: it is shown to
  whoever is refused. Window names are unique.
- **Inside a freeze** a promotion is refused `deploy_frozen` (exit 4; `--json`
  carries `refusal.eligible_at`, when it clears, and `refusal.freezes`, each a
  declared window's occurrence or an ad-hoc freeze by `freeze_id`; the message
  says both too, a control plane's in this machine's zone). The same on a
  self-hosted and a hosted env: retry from `eligible_at`.
  Admitted anyway: a redeploy of the release the env already runs, and, with
  `allow_rollback = True` (the default), a rollback: a release this env already
  ran with a PASS verdict (control plane), or ran and was not judged FAIL (a
  self-hosted env, whose ledger rarely holds verdicts). Recovery is never frozen.
- **`override`**: `"reason"` (default) lets a person promote through the
  freeze: `forge env deploy prod v1.4.0 --override-freeze "<why>"`, recorded
  on the promotion's `@forge/deploy_freeze` gate with who and why. A pipeline
  never can: forge refuses the flag (exit 9) under `CI`, a CI run identity,
  `--actor` or a machine token, and a control plane refuses it from a machine
  credential whatever forge sent. `"approval"` also needs the env's approvals
  quorum, so `approvals` must enforce one beyond the requester (only a control
  plane collects it, and Reliant Cloud does not yet, so there `"approval"` admits
  no override). `"none"` means the freeze is waited out or lifted.
- **`mode`**: declaring windows is the opt-in, so the default is `enforce`;
  `audit` admits and records what enforce would refuse; `off` judges nothing.
- The freeze clock is one definition (`release.ShapeFreeze.ActivePeriods`,
  `release.FreezesInForce`, `release.FreezeClearsAt`), so forge and a control
  plane agree on when a window holds.
- A freeze covers promotions only: not forge Changes (flag rollouts), and not
  `env start` / `env stop`.

## Ad-hoc freezes

```bash
forge env freeze set prod --until 2026-12-21T09:00 --timezone America/New_York --reason "incident 4411"
forge env freeze set prod --for 4h --reason "release night"     # --from <time> to start later
forge env freeze show prod [--all] [--json]                      # what holds now, until when, what is next
forge env freeze lift prod frz-… --reason "resolved"            # or --all; a person only
```

An ad-hoc freeze obeys the env's declared rules (mode, `allow_rollback`,
`override`; the defaults when it declares no `freeze`). Each is at most 31
days, and append-only: a lift is a second record, so the history of both
survives.

| | self-hosted env (this machine's ledger) | hosted env (control plane with `enforces-deploy-freeze`) |
|---|---|---|
| where they live | this machine's ledger, beside the rollback floors | the control plane (`SetDeployFreeze` / `LiftDeployFreeze` / `ListDeployFreezes`), visible to everyone in the org |
| who may set one | anyone who may promote | a **person** who may promote; a machine credential is refused (exit 9) |
| who may lift one | a person only (forge refuses CI, a machine token) | a person only; the control plane refuses a machine credential (exit 9) |
| `freeze show` | the env's KCL windows and this ledger's freezes, on this machine's clock | the control plane's own judgement: the rules and windows it **recorded** (from the env's last deploy, which may differ from an unpushed KCL edit), its freezes, what holds, when it clears, the next one |
| clock | this machine's | the control plane's; `--from` in the past (or unset) starts the freeze at the control plane's now |

A refusal from the control plane (a span over 31 days, an id that is not a
standing freeze) is exit 1 with its own sentence.

## What forge refuses

| Declared | Why it is refused |
|---|---|
| a window with both forms or half of one, no reason, an end before its start, a dated window over 31 days, an unknown IANA zone (or `Local`), or a name used twice | the window could not be judged, or is a `PINNED` in disguise |
| `override = "approval"` without approvals that enforce a quorum beyond the requester | the override would ask nobody but the person overriding |
| `mode = "enforce"` to a control plane that does not advertise `enforces-deploy-freeze` (refused by `forge env deploy`, not at render) | it would admit every promotion the freeze refuses; use `audit` until the control plane is upgraded |
