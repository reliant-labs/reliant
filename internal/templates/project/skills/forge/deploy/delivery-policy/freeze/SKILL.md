---
name: deploy/delivery-policy/freeze
description: `delivery_policy.freeze = forge.Freeze {…}` — deploy freezes per env: weekly or dated `forge.FreezeWindow`s in an IANA time zone inside which a promotion is refused `deploy_frozen`, rollbacks admitted by default, a person's recorded override (`override` = reason | approval | none), audit vs enforce, and what forge refuses at render. Declared only until the env's control plane advertises `enforces-deploy-freeze`. Use to stop weekend or holiday deploys to prod.
---

# Deploy freezes

**Declared only, enforced by nothing yet.** A control plane judges a freeze
once it advertises `enforces-deploy-freeze`. Until then forge refuses to
declare `enforce` to it (`forge env deploy` names the capability), and an
`audit` freeze is recorded in the shape and refuses nothing (a control plane
that predates freezes is sent the policy without it). An env with no
control plane may declare only `audit`, for the same reason.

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
- **Inside a window** a promotion is refused `deploy_frozen` (exit 4). Admitted
  anyway: a redeploy of the release the env already runs, and, with
  `allow_rollback = True` (the default), a release this env already ran with a
  PASS verdict. Recovery is never frozen.
- **`override`**: `"reason"` (default) lets a person promote through the
  freeze with a recorded reason; a machine token never can. `"approval"` also
  needs the env's approvals quorum, so `approvals` must enforce one beyond the
  requester (`required > 1` or `requester_counts = False`). `"none"` means the
  freeze is waited out or lifted.
- **`mode`**: declaring windows is the opt-in, so the default is `enforce`;
  `audit` admits and records what enforce would refuse.
- The control plane judges the windows with its own clock, never the caller's.
  The freeze clock is `release.ShapeFreeze.ActivePeriods` / `NextPeriod`.
- A freeze covers promotions only: not forge Changes (flag rollouts), and not
  `env start` / `env stop`.

## What forge refuses

| Declared | Why it is refused |
|---|---|
| a window with both forms or half of one, no reason, an end before its start, a dated window over 31 days, an unknown IANA zone (or `Local`), or a name used twice | the window could not be judged, or is a `PINNED` in disguise |
| `override = "approval"` without approvals that enforce a quorum beyond the requester | the override would ask nobody but the person overriding |
| `mode = "enforce"` on an env with no `control_plane` | nothing judges a freeze for an env forge promotes itself yet; use `audit` |
| `mode = "enforce"` to a control plane that does not advertise `enforces-deploy-freeze` (refused by `forge env deploy`, not at render) | it would admit every promotion the freeze refuses; use `audit` until the control plane is upgraded |
