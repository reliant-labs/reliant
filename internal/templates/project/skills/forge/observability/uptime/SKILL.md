---
name: observability/uptime
description: Uptime checks — outside-in HTTP probes of a hosted env's public frontends and routes, run by the platform on a schedule. `forge.UptimeCheck` / `forge.Uptime` in KCL (a url, a route, or a hosted target; method, interval, timeout, expected status and body), the checks forge derives with no declaration and how to opt out, a check that is recorded but never alerts (`default_alerts = False`), how a backend's route checks raise one alert per outage (`backend`, `min_grouped_checks`), the `uptime.check.up` / `uptime.check.duration` / `tls.cert.expiry_seconds` metrics, and the UptimeCheckFailing / CertificateExpiring alerts.
keywords:
  - uptime monitoring
  - is my site down
  - synthetic monitoring
  - pingdom
  - certificate expiry
  - ssl expiry
---

# Uptime checks

## Reading the results: `forge obs uptime`

```bash
forge obs uptime prod                              # every check, the last 7 days
forge obs uptime prod --check checkout --since 24h # one check
forge obs uptime prod --json                       # forge.obs.uptime/v1
```

One row per check: its state now (`up`, `down` with how long, `unknown` when
no probe in 15 minutes, `no-data` for a declared check never probed), its
availability (passed probes over probes in the range), failed probes, p50 and
p95 probe time, and the newest probe's result, status and age. Below the
table, every incident in the range: start, end (or `open`), duration, failed
probes and the last error.

```
CHECK     STATE    AVAILABILITY  FAILED  P50    P95    LAST PROBE            INCIDENTS
site      down 3m  86.667%       8/60    112ms  480ms  fail timeout 1m ago   2 (7m down)
checkout  no-data  -             -       -      -      -                     -
api       up       100%          0/60    40ms   95ms   pass HTTP 200 1m ago  -

3 checks: 1 up, 1 down, 0 unknown, 1 no data; 93.333% of 120 probes passed

INCIDENTS (UTC)
CHECK  STARTED           ENDED             DURATION  FAILED PROBES  LAST ERROR
site   2026-10-22 11:57  open              3m        3              timeout
site   2026-10-22 11:10  2026-10-22 11:14  4m        4              HTTP 503
```

Answer "is it down", "how available was it" and "when did it break" with
this, not hand-written SQL. `--json` carries every check's numbers, its
incidents (`checks[].incidents[]`), whether this checkout declares it
(`declared`, `source`, `url` or `target`), and a summary; `--fields
checks.check,checks.state` keeps what you read. It reads hosted envs only:
the prober runs on Reliant Cloud, so a local env has no results.
`--explain` prints the two statements; `forge obs query` runs them as written.

## What a check is

`ServiceSilent` notices that traffic stopped. It says nothing when nobody is
visiting. An uptime check asks the question from outside: *does this address
answer, right now, the way it should?*

The platform's prober requests each check on a schedule and writes the result
into the env's telemetry, so a check is queryable, alertable and visible to the
agent that triages the alert.

## What you get with no declaration

A **hosted** env (one with a `control_plane`, and not `lifecycle = "local"` or
`"ephemeral"`) is probed with nothing declared. Forge derives one check per:

| thing | check | request |
|---|---|---|
| `forge.OnHosted` frontend | `<frontend>` | `GET /` at its platform hostname |
| `forge.OnHosted` workload with an `expose = True` port | `<workload>` | `GET /` at its platform hostname |
| HTTPRoute whose route, listener or gateway names a host | `route-<route>` | `GET` its public URL; any answer below 500 is up (a route's own path may 404 or ask for a login) |

Every default is 60s interval, 10s timeout, and "up" is a 2xx or 3xx. They are
recorded in the release shape (`shape.uptime_checks`, `source: default`); the
control plane reads them from there. A route check (derived, or declared with
`route`) also records the backend its HTTPRoute sends to,
`backend: "<namespace>/<service>:<port>"`: routes to one Service share it, and
the alerts group by it (see [One outage, one alert](#one-outage-one-alert)).

A route no hostname names (only `localhost`) gets no check: `localhost` is not
a public address. A local env, and an env with no control plane, derives nothing.

## Declaring a check

```python
uptime = forge.Uptime {
    checks = [
        forge.UptimeCheck {
            name = "checkout"
            url = "https://shop.example.com/healthz"   # a public address
            expect_body = "ok"                          # the body must contain it (GET only)
        }
        forge.UptimeCheck {name = "billing", route = "billing"}                  # an HTTPRoute of this Bundle
        forge.UptimeCheck {name = "api-ready", target = "api", path = "/readyz"}  # a hosted workload or frontend
    ]
}
```

Exactly one target:

- `url` — an absolute http(s) address on the public internet, no credential.
- `route` — the name of an HTTPRoute in this Bundle; its public URL is the target.
- `target` — a hosted frontend or workload. The platform allocates its
  hostname, so the control plane resolves it; `path` is requested on it.

| field | default | |
|---|---|---|
| `method` | `GET` | `GET` or `HEAD` |
| `interval` | `60s` | `30s` to `10m` |
| `timeout` | `10s` | `1s` to `1m`, and shorter than the interval |
| `expect_status` | any 2xx or 3xx | statuses (`"200"`) or classes (`"2xx"`) |
| `expect_body` | none | substring, up to 256 bytes; needs `GET` |
| `default_alerts` | `True` | `False` keeps the check out of the uptime alerts (see [Alerts](#alerts)) |

A check you declare with a derived check's name replaces it. Regions are not
declared: v1 probes from the platform's own cluster.

## Opting out

```python
uptime = forge.Uptime {defaults = False}            # no derived checks (yours stay)
uptime = forge.Uptime {skip = ["route-admin"]}      # all but one
```

`skip` names derived checks; a name that matches none is refused at render.
An env with no checks has no uptime alerts.

## Only public addresses

The prober dials public endpoints only. A `url` naming a loopback, private,
link-local, cloud-metadata or cluster-internal host (including a name that
resolves to one) is refused when you declare it (`forge env render`), and the
prober's dialer refuses it again at connect time. A check is not a way to reach
inside the platform.

## What a check writes

Three gauges per check, one sample per probe, on the env's own telemetry
(`deployment.environment.name`), attribute `check`:

| metric | meaning |
|---|---|
| `uptime.check.up` | 1 passed, 0 failed. Carries `http.response.status_code`, and `error.type` when it failed: `timeout`, `dns`, `connect`, `tls`, `refused`, `status`, `body` |
| `uptime.check.duration` | seconds, request to end of response (or to the failure) |
| `tls.cert.expiry_seconds` | seconds until the served certificate expires; negative once it has. https checks only |

```
forge obs metrics query prod uptime.check.up --group-by check --since 3h
```

## Alerts

Two defaults, each with a warning and a critical level, only for an env that
has checks, static sites included (see `observability/alerts` for tuning and
for turning them off per env):

- `UptimeCheckFailing` (warning) after 3 failed probes in a row,
  `UptimeCheckDown` (critical) after 10.
- `CertificateExpiring` (warning) within 14 days, `CertificateExpiringSoon`
  (critical) within 3 days, an expired certificate included.

Both carry the why-fired payload: the last status (or how the probe failed),
the latency, the certificate's expiry and when the failure began.

### One outage, one alert

By default, every uptime and certificate alert keeps its own `check` label,
including route checks, preserving existing check-based routing and silences.
Grouping is explicitly opt-in: set `min_grouped_checks = 2` in the tuning params
of `uptime-check-failing` for backend grouping and of `certificate-expiring`
for host grouping. Before enabling it, update check-based routes and silences:
a grouped alert names only the representative check, even if it is healthy.

A backend behind 30 public routes has 30 derived checks, and they all fail when
it is down. With grouping enabled, the inbox, email, Autopilot, your Slack or
PagerDuty and the alert history all see one alert per outage:

| what fails | instance | labels |
|---|---|---|
| a url or target check (no backend) | one per check, as always | `check` |
| one route check, its backend's other checks passing | one, for that check | `check` (the failing one), `backend` |
| two or more route checks of one backend | one for the backend | `backend`, `grouped_by = "backend"`, `check` = the backend's first armed check by name |

- The grouped instance's why payload lists every failing check (finding
  `last_status`, `ref` = the check) and how many fail (`failing_checks`); its
  `dedupe_key` is `uptime_check/backend:<backend>/-`. A lone check keeps
  `uptime_check/<check>/-`.
- Checks of one backend start failing a probe or more apart. A check counts
  toward its backend's group once it fails *any* probe after the earliest
  current run of failures among them began, so the first check never pages on
  its own a minute before the rest join it, and one passing probe of a sibling
  does not split the group while the outage lasts. A sibling that fails only
  after a lone check has already alerted does move it into the group (a new
  instance, once).
- `CertificateExpiring` / `CertificateExpiringSoon` group route checks by the
  host their URL names (one host, one certificate): labels `host`,
  `grouped_by = "host"` and the representative `check`.
- The threshold is the param `min_grouped_checks` (default 0, disabled) on
  `uptime-check-failing` and `certificate-expiring`. A positive whole number
  enables grouping at that count; set it back to `0` to restore per-check
  alerts and their original labels.
- An env with no route check renders exactly the per-check rules it always
  did.

### A check that never alerts

A canary, a third-party dependency, or a status-page component someone else
is paged for: record the check, but alert on nothing.

```python
forge.UptimeCheck {name = "docs", url = "https://docs.example.com", default_alerts = False}
```

It is still probed, written to telemetry, drawn on the _Uptime_ dashboard and
shown on a status page; neither default reads it. A derived check is kept out
the same way: declare it under its derived name (which replaces it) with
`default_alerts = False`. The choice is made at render, in the alert rules
recorded with the release, so any control plane honours it.

`default_alerts` decides *whether* a check alerts. Where an alert goes and how
loud it is stay with routing: every uptime alert carries the label `check`, so
"alert, but never page" is a route (`forge.AlertRoute {match = {check = "docs"},
receiver = "slack"}` ahead of the route that sends `severity = critical` to the
pager), and env-wide levels are the default's tuning (`observability/alerts`).
If you opt in to backend grouping, route or silence on `backend` instead: it is on both the
lone and the grouped instance, while `check` on a grouped one names only the
backend's representative.

A prober that stops writing is not every check failing: `UptimeCheckFailing`
ignores a check whose newest probe is more than 15 minutes old. The platform
watches the prober itself with an external heartbeat.

## Availability and incidents

The built-in _Uptime_ dashboard (`uptime`, hosted environments only; a bundle
carries it once its control plane advertises `serves-dashboard-filter-params`)
draws the checks from the gauges, with four statements `pkg/obsquery` exports as
sql-panel SELECTs (`UptimeSummarySQL`, `UptimeTimelineSQL`, `UptimeChecksSQL`,
`UptimeIncidentsSQL`), so `forge obs query` and the console run the same text.
`forge obs uptime` reads the same probes with the same definitions:

- **availability** is the share of the range's probes that passed;
- an **incident** is a run of consecutive failed probes, at least 3 long: it
  opens at the run's first failure and closes at the next passing probe, so
  two outages a pass apart are two incidents. One open at the end of the range
  has no end. Each check's probes are read from its last passing probe before
  the range (up to 30 days back), so an incident already open when the range
  starts begins where it began;
- a check's **status** at the end of the range is `unknown` when its newest
  probe is more than 15 minutes old, `down` while an incident is open, else
  `up`.

## A status page

`forge.StatusPage` turns checks into public components for your own users:
`observability/status-page`.
