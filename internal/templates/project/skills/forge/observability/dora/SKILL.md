---
name: observability/dora
description: DORA metrics — deployment frequency, lead time for changes, change failure rate and time to restore (MTTR) — of a deployed env, read from the CLI with `forge obs dora` (per day, week or month with --by) and drawn by the Releases dashboard's Delivery panel; both are the control plane's GetDoraMetrics over its release ledger (promotions and rollbacks) and alert history, each figure with its definition. Also how often and how safely a team ships, delivery performance, rollback rate.
keywords:
  - dora
  - dora metrics
  - deployment frequency
  - deploy frequency
  - lead time for changes
  - lead time
  - change failure rate
  - time to restore
  - mean time to restore
  - mttr
  - delivery performance
---

# DORA metrics: how often and how safely an env ships

**Asked how often a team deploys, how long a change takes to reach prod, how
often a deploy fails or how fast it recovers? Run `forge obs dora`. Do not
count releases by hand, from git or from CI runs.**

```bash
forge obs dora prod                              # the four figures over the last 30 days
forge obs dora prod --since 90d --by week        # plus one row per ISO week
forge obs dora prod --json                       # forge.obs.dora/v1
forge obs dora prod --json --fields totals.change_failure_rate
forge obs dora prod --failure-window 48h         # a rollback within 48h fails a deployment
```

| Figure | What it counts |
|---|---|
| deployment frequency | promotions that put a different release in the env, per day; rollbacks and re-applies of the running release are counted beside it, not in it |
| lead time | the release's source commit time to its promotion, median and mean, over the deployments whose release recorded a commit time; the rest are `unknown_changes`, never imputed |
| change failure rate | the share of deployments rolled back within `--failure-window` (default 24h) of being promoted |
| time to restore | a failed deployment to the rollback that restored the release before it (`source: release_ledger`); separately, the platform `DeployFailed` alert firing to resolved (`alert_time_to_restore`, `source: alert_events`), with incidents still open as `ongoing` |

The table is a summary: the authoritative definition of each figure is the
one the control plane sends with it, printed under the table and in the JSON
as `totals.<figure>.definition`. Quote that, not this table.

## Where the figures come from

The control plane computes them, once, from its release ledger (every
promotion of the env, in order) and its alert history:
`DeliveryInsightsService.GetDoraMetrics`. That is the read the Releases
dashboard's **Delivery** panel (`kind: delivery`, `observability/dashboards`)
makes, with the same default failure window, so `forge obs dora <env>` over the
dashboard's range shows the panel's numbers. Forge recomputes nothing.

- **A rollback** is a promotion recorded as one, or of a release older than the
  one running (it first ran here before the running release did). Forge
  recovers by rolling forward, so most rollbacks are recognised from the
  promotion order, not labelled. Promoting the newer release again after a
  rollback is a deployment, not a second rollback.
- **Windows** are half-open, and a deployment belongs to the window it was
  promoted in. A rollback just after the window still fails a deployment inside
  it.
- `--by day|week|month` splits the range at UTC calendar boundaries (ISO weeks
  start Monday) and reads each window separately; the first and last are cut to
  the range, and their per-day figure is over their own length. `totals` is the
  whole range as one window, so it is not the sum or mean of the windows'
  rates. `--limit` keeps the newest windows (default 60, at most 120;
  `truncated` and `omitted` say it cut).
- `--since` defaults to 30d (the panel's), at most 366d; `--from`/`--to` take
  RFC 3339 times.

## Reading the answer

- **Lead time with `unknown_changes`:** those releases were cut from a dirty
  tree, a non-git build or a forge older than commit-time recording. Report the
  measured count beside the median: `median 3h12m over 12 of 14 deployments`.
- **No change failure rate** (`rate` absent, `-` in the table) means no
  deployments in the window: 0/0 is not a rate. A deployment younger than the
  failure window that has not been rolled back counts as not failed.
- **No `alert_time_to_restore`** means this control plane does not wire alert
  history to the figure; it is not zero incidents.
- A handful of deployments is not a trend: say how many each figure rests on.
- What failed and when: `forge obs changes <env> --from … --to …` (the
  `suggested` commands carry the range); one release's verdict is
  `forge obs check <env> --promotion <id>` (`observability/check`).

## Which envs have figures

Only an env whose releases the control plane records: one forge deploys
(`forge env deploy <env>`) or whose deploys are recorded with
`forge release record` (`deploy/record`). A local env (`forge env up`, also a
hosted-dev env whose telemetry alone is hosted) records its releases on the
machine that ran it, so `forge obs dora dev` exits 2 and names
`forge env releases list dev`, which lists them. Reading needs `obs:read` on the
org (a person's `forge login` is elevated for it).

Exit codes are the obs family's: 0 with figures (zero deployments included),
1 for a wrong flag (`--by hour`, a range over 366d, a failure window that is
not whole hours from 1h to 168h), 2 when forge could not look (no credential,
a control plane that does not serve GetDoraMetrics yet, a local env).

## The panel from the CLI

A dashboard's delivery panel carries no SQL: its data is the control plane's
Postgres ledger, not telemetry. `forge obs query <env> --panel <file>` runs it
anyway, as this read, one row per figure (`metric`, `source`, `value`, `unit`,
`observations`, `definition`):

```bash
echo '{"id":"dora","kind":"delivery"}' > dora.json
forge obs query prod --panel dora.json --since 30d
```

The other ledger kinds have their own verbs: a `promotions` panel is
`forge obs changes`, a `release_health` panel is `forge obs check`.
