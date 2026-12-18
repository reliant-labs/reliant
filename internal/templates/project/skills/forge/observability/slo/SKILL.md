---
name: observability/slo
description: Service level objectives per workload — `forge.Slo` on `Workload.slos` (availability or latency over a rolling 7–30 day window, selected by rpc procedure), per-env patches with `forge.patch_slos` (a lower target in staging, disabled in a preview), the multi-window burn-rate alerts forge derives from each (14.4x / 6x pages, 1x ticket, ordinary alert rules), and the per-env `DeliveryPolicy.error_budget` control that turns a spent budget into a promotion freeze. What runs today (the burn alerts, everywhere) and what is declared only until the control plane advertises `enforces-error-budget` (budgets, `@forge/slo/*` gates, the freeze). Use to say "checkout succeeds 99.9% of the time" in code and be paged when it stops.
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
| The remaining budget, its chart and a CLI to read it | **not yet**: computed by a control plane that ships `SloService` (and a later forge CLI) |
| `DeliveryPolicy.error_budget` (gates, the freeze, the floor) | **declared only** until the env's control plane advertises `enforces-error-budget`. forge refuses `mode = "enforce"` to one that does not, and on an env with no control plane; `audit` is recorded and refuses nothing |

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
`@forge/error_budget`. A refusal is `slo_budget_exhausted` or `slo_burning`
(exit 4). The `@forge/` names are the ledger's own, like
`@forge/deploy_freeze`: `@` is not a gate name a caller may use
(`release.ValidateRequiredGateName`), so a CI step cannot forge an SLO pass,
and `required_gates` cannot name one. **Until the control plane advertises
`enforces-error-budget`, none of this happens**: the policy is in the shape,
and nothing computes a budget.

## In the release shape

`shape.slos` (Go: `release.ShapeSlo`) holds each enabled SLO — workload,
name, the `service.name` its metrics carry, kind, target, `window_days`,
procedures, `latency_threshold`, `min_requests` — sorted by key, and is
omitted when an env declares none. `shape.delivery_policy.error_budget`
(`release.ShapeErrorBudget`) spells out every field. Both are bundle
features (`shape-slos`, `shape-error-budget`): a control plane that predates
them is sent the shape without them, and still evaluates the burn alerts,
which are plain `shape.alerts`.
