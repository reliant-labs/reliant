---
name: observability/slo
description: Service level objectives per workload — `forge.Slo` on `Workload.slos` (availability or latency over a rolling 7–30 day window, selected by rpc procedure), per-env patches with `forge.patch_slos` (a lower target in staging, disabled in a preview), the multi-window burn-rate alerts forge derives from each (14.4x / 6x pages, 1x ticket, ordinary alert rules), and the per-env `DeliveryPolicy.error_budget` control that turns a spent budget into a promotion freeze. `forge obs slo list|show|check|suggest` (budget left, burn rates, the error-budget verdict as an exit status, targets proposed from 28 days of traffic) and `forge env deploy --slo-fix` / `--override-error-budget`. What runs today (the burn alerts and `obs slo`, everywhere) and what is declared only until the control plane advertises `enforces-error-budget` (`@forge/slo/*` gates, the freeze). Use to say "checkout succeeds 99.9% of the time" in code and be paged when it stops.
---

# SLOs and error budgets

An SLO is an absolute objective — "99.9% of checkout's requests succeed,
over 28 days" — where release health (`observability/release-health`) is a
relative one (this release against the last). They complement each other:
release health judges each release; an SLO judges the service over time,
across releases. The **error budget** is what the target leaves:
`1 - target` of the window's requests may fail (0.999 over 28 days: one in a
thousand).

## What is live, and what is declared only

| Part | Status |
|---|---|
| `forge.Slo` on a workload, recorded in the release shape (`shape.slos`) | **live**: validated at render, recorded on every cut |
| The burn-rate alerts each SLO generates | **live everywhere** alert rules run: the control plane evaluates them for a hosted env, `forge env up`'s evaluator locally (`forge obs alerts run`). They route, silence and page like any rule |
| `forge obs slo list\|show\|check\|suggest`: SLI, remaining budget, burn rates, the error-budget verdict, suggested targets | **live everywhere**: computed by forge from the env's raw `rpc.server.*` metrics, through the same sql path as `forge obs query --sql` (the local ClickStack, or the control plane's QueryPanel). A hosted env whose control plane advertises `serves-slo-status` is read from the budgets it records (its `SloService`) instead, while they are fresh (`source` says which) |
| `DeliveryPolicy.error_budget` (gates, the freeze, the floor) | **declared only** until the env's control plane advertises `enforces-error-budget`. forge refuses `mode = "enforce"` to one that does not, and on an env with no control plane; `audit` is recorded and refuses nothing. `forge obs slo check` computes the same verdict anywhere |
| `forge env deploy --slo-fix "<why>"`, `--override-error-budget "<why>"` | **sent** on every hosted promotion; **honoured** only by a control plane that advertises `enforces-error-budget` (one that does not discards them: it refuses nothing to get past). On an env with no control plane they change nothing and the deploy says so |

## Declare an objective

On the workload that serves the rpcs, in the base declaration:

```kcl
api = fw.Workload {
    name = "api"
    # ...
    slos = [
        forge.Slo {
            name = "checkout-availability"
            selector = forge.SloSelector {procedures = ["/shop.v1.CheckoutService/*"]}
            availability = forge.SloAvailability {}
            target = 0.999
        }
        forge.Slo {
            name = "search-latency"
            selector = forge.SloSelector {procedures = ["/shop.v1.SearchService/Search"]}
            latency = forge.SloLatency {threshold = "250ms"}
            target = 0.95
            window = "7d"
        }
    ]
}
```

| Field | Meaning |
|---|---|
| `name` | lowercase letters, digits and `-`; unique in the workload. The SLO's key is `<workload>/<name>` |
| `selector` | `procedures` (`/pkg.Service/Method`, or `/pkg.Service/*` for a whole service) and `exclude_procedures`. Unset: every rpc the workload serves |
| `availability` | a request is **bad** when it failed with a server fault (`error_class = server`). User errors (invalid argument, not found, permission denied) and canceled calls burn nothing: the same errors `ServiceErrorRateHigh` counts (`observability` has the error-class table) |
| `latency` | a request is **bad** when slower than `threshold`, which must be one of `rpc.server.duration`'s bucket bounds (5ms 10ms 25ms 50ms 75ms 100ms 250ms 500ms 750ms 1s 2.5s 5s 7.5s 10s), so the count is exact, never interpolated |
| `target` | in `[0.9, 1)`; 1.0 leaves no budget |
| `window` | `7d`, `14d`, `28d` (default) or `30d`, rolling |
| `min_requests` | a window with fewer eligible requests burns nothing and its alert never fires (default 100) |
| `alerts` | the burn windows (below); `forge.SloAlerts {enabled = False}` declares the objective and pages nobody |
| `labels` | copied onto the burn alerts (`team = "payments"`), for routing |
| `enabled` | `False` drops the objective and its alerts from an env |

Set exactly one of `availability` or `latency`. SLOs count **rpcs only**
for now (Connect services on a `kind = "service"` workload); a route or a
frontend has no SLI yet. The SLI is read from the `rpc.server.*` metrics
every forge server emits, never from spans (spans are sampled). The env must
have observability on.

## Per env: patch, never fork

The base declaration is complete; each env's `main.k` changes only what
differs, by SLO name:

```kcl
# deploy/kcl/staging/main.k — a looser target
wl.api | {slos = forge.patch_slos(wl.api.slos, {"checkout-availability": {target = 0.99}})}

# deploy/kcl/preview/main.k — too little traffic to judge
wl.api | {slos = forge.patch_slos(wl.api.slos, {"checkout-availability": {enabled = False}, "search-latency": {enabled = False}})}
```

`forge.patch_slos` refuses a name the workload does not declare, so a typo
cannot patch nothing. There is no project-wide SLO setting.

## The burn-rate alerts

forge lowers every enabled SLO into one ordinary alert rule per burn window
(the Google SRE workbook's multi-window, multi-burn-rate alerts). A burn
rate of 1 spends exactly the budget over the window; the rule holds while
the burn rate exceeds `factor` over **both** the long and the short window,
so it pages fast on a sharp burn and clears soon after the burn stops:

| Window (`long` / `short`) | Factor | Severity | Means |
|---|---|---|---|
| 1h / 5m | 14.4 | critical | 2% of a 28-day budget gone in an hour |
| 6h / 30m | 6 | critical | 5% gone in six hours |
| 72h / 6h | 1 | warning | 10% gone in three days |

Each rule is named `SloBurn_<workload>_<slo>_<long>` (`-` read as `_`),
labelled `severity`, `service`, `slo = "<workload>/<slo>"`, `slo_window` and
`release_health = "exclude"` (a budget spans releases, so a burn never fails
the newest release's verdict), and recorded in `shape.alerts` beside your
own rules: `forge env shape <env>` lists them, `forge obs alerts check`
validates them, and a rollback restores the rules of the release it returns
to. Route them like any alert:

```kcl
routes = [
    forge.AlertRoute {match = {slo = "api/checkout-availability", severity = "critical"}, receiver = "pagerduty-payments"}
    forge.AlertRoute {match = {}, receiver = "slack"}
]
```

Tune the windows on the SLO, not in `Alerts.defaults` (durations are Go's:
`72h`, never `3d`; `short` at least `1m` and shorter than `long`):

```kcl
alerts = forge.SloAlerts {windows = [
    forge.SloBurnWindow {long = "1h", short = "5m", factor = 14.4, severity = "critical"}
    forge.SloBurnWindow {long = "24h", short = "2h", factor = 3, severity = "warning"}
]}
```

An `AlertRule` of your own that takes a burn alert's name is refused at
`forge env shape`. A rule's expr reads the raw metrics of its long window,
so it costs a scan of that window per evaluation; the evaluation interval
grows with the short window (1m, 3m, 36m for the defaults).

## The error budget as a promotion control

What a spent budget blocks is the **receiving env's** decision, on its
delivery policy (`deploy/delivery-policy`):

```kcl
delivery_policy = forge.DeliveryPolicy {
    error_budget = forge.ErrorBudget {}                                   # audit every SLO
}
delivery_policy = forge.DeliveryPolicy {
    error_budget = forge.ErrorBudget {mode = "enforce", slos = ["api/*"], min_remaining = 0.1}
}
```

| Field | Default | Meaning |
|---|---|---|
| `mode` | `audit` | it can block a deploy, so audit first (the delivery-policy rule) |
| `slos` | `["*"]` | `"*"`, `"<workload>/*"` or `"<workload>/<slo>"`; a selector naming no enabled SLO of the env is refused at render |
| `min_remaining` | `0.0` | fraction of the budget that must be left; 0 refuses only an exhausted one |
| `block_on` | `["critical"]` | burn-alert severities that refuse while firing |
| `freeze` | `features` | while failed: a rollback (a release this env already ran) and a promotion that declares a fix (`--slo-fix "<why>"`) pass, feature releases are refused. `all`: only a rollback passes |
| `floor` | `False` | also raise a declared rollback floor (reason `slo:…`) at the last release that had budget, while it is spent |
| `on_thin` | `pass` | what an SLO under its `min_requests` counts as |

Once the control plane judges it, each selected SLO is recorded on the
promotion as the gate `@forge/slo/<workload>/<slo>` (passed, failed or
skipped, with the remaining budget and burn), and the control's verdict as
`@forge/error_budget`. A refusal (exit 4, retry later) is
`slo_budget_exhausted`, `slo_burning`, `slo_thin` (too quiet to judge under
`on_thin = "fail"`) or `slo_status_stale` (the control plane has no budget
computed in the last ten minutes, so an enforcing control fails closed: wait
for its recorder and retry). The `@forge/` names are the ledger's own, like
`@forge/deploy_freeze`: `@` is not a gate name a caller may use
(`release.ValidateRequiredGateName`), so a CI step cannot forge an SLO pass,
and `required_gates` cannot name one. **Until the control plane advertises
`enforces-error-budget`, none of this happens**: the policy is in the shape,
no promotion is judged, and `forge obs slo check` (below) is the only place
the verdict is computed.

## Read the budget: `forge obs slo`

```bash
forge obs slo list prod                       # every SLO: SLI, budget left, burn 1h/6h, state, gate
forge obs slo show prod api/checkout-availability   # one SLO: burn windows, which releases spent the budget
forge obs slo check prod                      # the error-budget verdict, as an exit status
forge obs slo suggest prod --workload api     # targets from 28 days of traffic, as KCL
```

The objectives are the env's declaration **in this checkout**. Where the
budgets come from is the document's `source`:

- **`control_plane`**: a hosted env whose control plane advertises
  `serves-slo-status` records every SLO's budget itself (`SloService`,
  from a rollup of the same metrics with the same rules) — the figures its
  promote-time gate judges, read in milliseconds. Used only when every SLO
  the read selects is recorded, judged, computed in the last ten minutes,
  and defined as this checkout declares it (target, window, selector,
  `min_requests`); each SLO then carries `computed_at`. Its burn windows
  fire per severity (the control plane records which severities fire), and
  a window it does not count (5m, 30m, 72h) has no rates.
- **`rpc_metrics`**: otherwise, the env's `rpc.server.*` metrics over each
  SLO's window ending now, read with exactly the burn alerts' rules. A 28-day
  window reads 28 days of raw metrics, so expect a hosted read to take
  seconds. When the control plane could have answered and did not,
  `source_detail` says why (not advertised, stale, unjudged, defined
  differently from this checkout, `--to`, instance narrowing).

`--to` moves "now" (and so always counts the metrics); `--explain` prints the
metrics SQL, `--json` the documents below.

- **Budget left** is `1 - (bad / requests) / (1 - target)` over the window: 1
  untouched, 0 spent, below 0 overspent. A **burn rate** of 1 spends exactly
  the budget over the window.
- **State**: `ok`; `burning` (a burn alert's condition holds now: both its
  windows over its factor, the long one with `min_requests`); `exhausted`
  (budget left ≤ 0); `thin` (fewer than `min_requests` in the window: not
  judged).
- **`check`** judges each SLO the env's `error_budget` selects as the gate
  would: `slo_budget_exhausted` at or under `min_remaining`, `slo_burning`
  while a burn window of a `block_on` severity fires. With no `error_budget`
  declared it judges every SLO by the defaults. Exit **0** pass, **1** an SLO
  failed (`reason_code` says which), **2** cannot tell: a thin SLO
  (`low_traffic`; `--allow-thin` exits 0; with `on_thin = "fail"` it is a
  failure instead), no SLO selected (`no_slos`), or the metrics unreadable.
  `--slo <workload>/<slo>` narrows. It is the verdict, not the record: the
  control plane records the gate at promote.
- **`show`** splits the window by `service.version`: each release's requests,
  bad requests and share of the bad ones — which release spent the budget.
- **`suggest`** proposes, per rpc, the strictest target the range met while
  spending at most **half** its budget, and only when that budget holds at
  least 10 requests. Availability climbs 90 / 95 / 99 / 99.5 / 99.9 / 99.95 /
  99.99%; latency proposes 95% at the smallest bucket bound 97.5% of requests
  finished within. An rpc a declared SLO already selects is `covered_by` it and
  left out of the KCL; the health check is never proposed. It writes nothing.

| Document | Holds |
|---|---|
| `forge.obs.slo.list/v1` | `scope`, `source` (`control_plane` or `rpc_metrics`), `source_detail`, `slos[]` |
| `forge.obs.slo.show/v1` | `slo`, `releases[]` (`version`, `requests`, `bad`, `bad_share`) |
| `forge.obs.slo.check/v1` | `verdict` (`pass`, `fail`, `thin`, `none`), `reason_code`, `policy` (`declared`, `mode`, `slos`, `min_remaining`, `block_on`, `on_thin`), `slos[]` each with `verdict`, `reason_code`, `summary` |
| `forge.obs.slo.suggest/v1` | `rpcs[]` (`service`, `workload`, `procedure`, `requests`, `bad`, `covered_by`, `skipped`, `suggestions[]`), `kcl` |

Each SLO in `slos[]` / `slo` carries `key`, `kind`, `target`, `window`,
`requests`, `bad`, `sli`, `budget_remaining`, `burn_rate_1h`, `burn_rate_6h`
(null with no request), `state`, `gate` (absent when the error budget selects
it not) and `burn_windows[]` (`long`, `short`, `factor`, `severity`,
`burn_rate`, `short_burn_rate`, `requests`, `firing`), plus `computed_at` from
the control plane. Every document carries `source` and `source_detail`.
`--help` lists every `--fields` path.

## Past a spent budget: `--slo-fix`, `--override-error-budget`

When the control plane refuses a promotion `slo_budget_exhausted`,
`slo_burning` or `slo_thin` (exit 4), three ways through, each recorded
(`slo_status_stale` is the recorder's lag, not the budget: retry shortly, or
override):

- **Roll back**: a release this env already ran always passes.
- **Declare a fix**: `forge env deploy prod v1.4.1 --slo-fix "reverts the slow query"`.
  Under `freeze = "features"` (the default) a declared fix is admitted while
  feature releases are refused; under `"all"` it is not.
- **Override**: `forge env deploy prod v1.4.1 --override-error-budget "INC-9: the outage is upstream"`,
  for one promotion, recorded with who.

Both travel on the promotion request (`errorBudgetOverrideReason`,
`sloFixReason`); see the status table for where they are honoured.

## In the release shape

`shape.slos` (Go: `release.ShapeSlo`) holds each enabled SLO — workload,
name, the `service.name` its metrics carry, kind, target, `window_days`,
procedures, `latency_threshold`, `min_requests` — sorted by key, and is
omitted when an env declares none. `shape.delivery_policy.error_budget`
(`release.ShapeErrorBudget`) spells out every field. Both are bundle
features (`shape-slos`, `shape-error-budget`): a control plane that predates
them is sent the shape without them, and still evaluates the burn alerts,
which are plain `shape.alerts`.
