---
name: observability/status-page
description: A status page for an app's own users, built on its uptime checks. `forge.StatusPage` in the env's KCL (title, logo, links, accent colour, and components that each name uptime checks), what render refuses, the `status_page` release-shape field, the forge.status/v1 document and the `forge/pkg/statuspage` renderer (index.html, feed.atom, status.json), and what a public page never shows.
---

# Status page

A status page tells an app's own users whether the app works: one row per
component, its current state, 90 days of daily availability bars, and the
incidents and maintenance the team published. Its numbers come from the env's
uptime checks (`observability/uptime`), so it needs no second monitor.

It is **opt-in only**. An env that does not declare `forge.StatusPage` gets no
page: nothing is rendered, recorded or published, and no scaffold adds one.
Declaring a page does not publish it either (see below).

**What exists (v1.12.0 and later):** the declaration and its render checks, the
`status_page` field of the release shape, and the `forge/pkg/statuspage`
document and renderer. From v1.37.0, `forge obs statuspage incident open|update|resolve|list`
drafts an env's status incidents on a control plane that serves them (see
"Drafting incidents" below), and from v1.47.0 `forge obs statuspage maintenance
schedule|update|cancel|list` drafts its maintenance windows ("Drafting
maintenance windows"). **Not built:** hosting a public page for a customer's
own app, and serving it from a hostname. The
"going public" paragraph below describes the design; do not promise it to a
user. Reliant's own page (status.reliantlabs.io) uses the same
document format from its own control-plane endpoint.

## Declaring the components

```python
uptime = forge.Uptime {
    checks = [forge.UptimeCheck {name = "api-ready", target = "api", path = "/readyz"}]
}
status_page = forge.StatusPage {
    title = "Acme status"
    logo_url = "https://acme.com/logo.svg"         # https only
    accent_color = "#5b21b6"                       # decoration only, never a text colour
    links = [forge.StatusLink {label = "Support", url = "https://acme.com/help"}]
    components = [
        forge.StatusComponent {name = "Website", checks = ["web"]}
        forge.StatusComponent {name = "API", checks = ["api-ready", "route-billing"], description = "REST and webhooks"}
    ]
}
```

A component is a public name for one or more checks of this env, and its state
is the worst of theirs. The page is opt-in per component: a check no component
names never appears on it, so a derived `route-admin` check cannot leak.

A check a component names still feeds the uptime alerts like any other. A
check that exists only for the page (a dependency watched but not owned, or
one another alert already pages for) is declared with `default_alerts = False`:
it is probed and shown, and never alerts (`observability/uptime`).

`checks` must name checks in the env's final list: the derived ones
(`<frontend>`, `<workload>`, `route-<route>`), minus `Uptime.skip`, plus
`Uptime.checks`. Render refuses any other name and lists the checks the env
has. Other rules: 1 to 50 components with unique names (up to 64 characters),
a description up to 200 characters, a title up to 100, at most 10 links, and
http(s) link URLs with no credential.

The resolved page is recorded in the release shape as `status_page` (checks
sorted, components in your order). `forge env render <env>` shows it.

## What is not declared

Whether the page is public. Going public is a separate, audited act by a
person in the control plane, like binding a domain, so rolling back a release
can neither publish nor unpublish a page. Incidents, maintenance windows and their updates are live
control-plane state too, written by people (agents may draft).

## Drafting incidents

An incident is the written notice about a problem, and an agent or a person
drafts it from the CLI. **Forge only drafts**: nothing is public until a person
publishes the draft in the Reliant console (Observability › Uptime & Status
page). The control plane refuses to publish for any CLI login or token, an
agent's included.

```bash
forge obs statuspage incident open prod --title "Deploys are queued" --impact major \
    --component hosted-deploys --body "Deploys are waiting longer than usual; we are looking into it."
forge obs statuspage incident list prod            # open ones, drafts included; --all adds resolved
forge obs statuspage incident update prod si_123 --status identified --body "A stuck worker; restarting it."
forge obs statuspage incident resolve prod si_123  # drafts the resolving update
```

- `--impact` is minor, major or critical; `--status` is investigating,
  identified, monitoring or resolved (a new incident cannot open resolved).
- `--component` is a component's id: its declared name slugged ("Hosted
  deploys" is `hosted-deploys`). An id the current release does not declare is
  refused.
- `update` and `resolve` read the incident's revision and send it; when the
  incident changed in between they read it again and retry once.
- Drafting needs `status:write` (a person's `forge login` is elevated for it; a
  CI or agent token must carry it); `list` needs `obs:read`.
- `--json` prints `forge.obs.statuspage.incident/v1` (open, update, resolve:
  the incident, the drafted `update_id`, and `publish.where`/`publish.url`) or
  `forge.obs.statuspage.incidents/v1` (list). An incident's `status` is
  `draft` while nothing of it is published; `drafts_pending` counts the updates
  waiting for a person.
- Exit 1: a wrong flag, an unknown incident or component, or an env whose
  release declares no `forge.StatusPage` (no page, so no incidents). Exit 2:
  forge could not look, including a control plane that does not serve status
  incidents yet.

## Drafting maintenance windows

A maintenance window is planned downtime of some components, from a start to
an end. Forge drafts it the way it drafts an incident: `schedule` writes the
window with a draft first update, and nothing is public until a person
publishes that update in the console (Observability › Uptime & Status page),
which publishes the window.

**Publishing needs the console's maintenance view**, which ships separately
from the control plane's maintenance API: a console without it lists only
incidents. Until a person can publish a window there, a scheduled window stays
a draft that the page never shows, so tell the user that rather than promising
the window is announced. `list` shows whether a window is public.

```bash
forge obs statuspage maintenance schedule prod --title "Database upgrade" --component api \
    --start 2026-12-20T02:00:00Z --duration 2h \
    --body "The API is read-only while we upgrade its database." --silence-alerts
forge obs statuspage maintenance list prod          # current ones, drafts included; --all adds past and cancelled
forge obs statuspage maintenance update prod sm_123 --body "Halfway there." --status in_progress
forge obs statuspage maintenance update prod sm_123 --end now   # end it early (a draft window)
forge obs statuspage maintenance cancel prod sm_123             # only before it starts
```

- A window's status is read from the clock: `scheduled` before `--start`,
  `in_progress` until its end, `completed` after; or `cancelled`. It is at
  most 7 days long, starts at most a year ahead, and must end in the future.
  `--start`/`--end` take RFC 3339 or `now`; `--duration` sets the end from the
  start.
- `--silence-alerts` silences the covered components' uptime alerts for the
  window, from when a person publishes it.
- `update` changes a window's `--title`, `--start` (before it starts),
  `--end`/`--duration`, `--component` (replacing them) or
  `--silence-alerts=true|false`, and with `--body` drafts its next update
  (`--status` scheduled, in_progress or completed; default the window's
  status). **Once a person has published a window, only a person changes or
  cancels it, in the console**: forge is refused (`console_session_required`)
  and exits 1 saying so. Its next update is still drafted from the CLI.
- `cancel` works only before the window starts; a started window is ended
  with `update <env> <id> --end now` (the refusal names that command).
- Every write reads the window's revision and sends it; when the window
  changed in between, it reads it again and retries once.
- Scheduling, changing and cancelling need `status:write`; `list` needs
  `obs:read`.
- `--json` prints `forge.obs.statuspage.maintenance/v1` (schedule, update,
  cancel: the window, `changed`, the drafted `update_id`, and
  `publish.where`/`publish.url`) or `forge.obs.statuspage.maintenances/v1`
  (list). `public` says whether the page shows a window, `drafts_pending`
  counts the updates waiting for a person, and an update's `status` is the
  step it announces.
- Exit 1: a wrong flag, an unknown window or component, a published or started
  window, or an env with no `forge.StatusPage`. Exit 2: forge could not look,
  including a control plane that does not serve maintenance windows yet.

## States

| state | when |
|---|---|
| operational | every check's newest probe passed, and no check has an open run of failures |
| degraded | a recent probe failed, but no run reached 3 failures |
| outage | an uptime incident is open on a check (3 or more failed probes in a row) |
| maintenance | a published maintenance window covering the component is active |
| no data | the newest probe is older than 15 minutes, or there are none; never shown as operational |

A person may override a component's state (a single-region false positive);
the page labels it "set manually". The page shows each state as an icon and a
word, never colour alone.

## The document and the renderer

The page is one JSON document, `forge.status/v1`, and one renderer, both in
`forge/pkg/statuspage` (`forge project libraries statuspage` prints the API).
`statuspage.Render(doc)` validates the document and returns `index.html`
(no JavaScript, no third-party script, a strict CSP), `feed.atom` (one entry
per incident and maintenance window) and the canonical `status.json`. The same
document gives the same bytes. `statuspage.Decode` reads a `status.json` back
and refuses an unknown schema or field. With no Reliant account, fill a
document from your own monitor and render the same page.

The document is an allowlist. It carries the page's title, logo, links and
accent colour, component names, descriptions and states, daily availability,
and published incident and maintenance text with times. It never carries check
names, URLs or hostnames, HTTP statuses, error types, latency, certificate
expiry, env, org or project ids, alert names, issue titles, who published an
update, whether an agent drafted it, or any draft. Update bodies are plain
text: blank lines make paragraphs, and every character is escaped.

Probes run from one region (the platform's cluster), and the page is served by
the same platform as a hosted app, so an outage of the platform's static
hosting takes the page down with the site.
