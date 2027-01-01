---
name: observability/status-page
description: A status page for an app's own users, built on its uptime checks. `forge.StatusPage` in the env's KCL (title, logo, links, accent colour, light/dark/auto theme, and components that each name uptime checks), what render refuses, the `status_page` release-shape field, the forge.status/v1 document and the `forge/pkg/statuspage` renderer (index.html, feed.atom, status.json), and what a public page never shows.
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
    accent_color = "#5b21b6"                       # decoration only: a thin stripe at the top
    theme = "auto"                                 # "auto" (default), "dark" or "light"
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

### Theme, logo and accent

The page has a light and a dark palette, each designed for contrast on its own
background (every text 4.5:1, every state icon, availability bar and focus ring
3:1, checked from the rendered page). `theme = "auto"`, the default, follows
each visitor's light or dark preference; `"dark"` or `"light"` fixes it. Print
is always dark text on white.

The logo sits on the theme's background, and the page cannot recolour it. Use
one logo that reads on both a near-black and a white background (a mark with
its own fill, or a colour that holds on both), or fix the theme to the one
your logo was drawn for. The logo is also the page's favicon.

The accent colour is decoration only: a 3px stripe along the top of the page,
never text, a state or the focus ring, so no colour can break the page's
contrast. With no accent and no logo the page still looks finished.

A control plane that predates `theme` is sent the page without it, and its
page follows the visitor's preference.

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

The console's Uptime & Status page lists a window with its updates and
publishes, edits, ends and cancels it; until a person publishes it there, a
scheduled window stays a draft the page never shows (`list`'s PUBLIC column).
`--json` gives the page as `publish.where` and, for a known project,
`publish.url`.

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
the page labels it "Set by our team". The page shows each state as an icon and
a word, never colour alone, and a day's bar below 99.9% has a notch cut from
its top (deeper below 99%), which the legend under the components shows too.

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

A component's document may also carry `since` (when its current problem
began; the page says "since" only then, never inventing a time) and
`availability` (the share of all probes in the shown days that passed; the
page shows it as "uptime", and without it shows the mean of the daily figures,
labelled "average daily uptime"). Relative times ("about 25 minutes") are
measured from the document's `generated_at`, so the same document still gives
the same bytes; they say "about" and sit beside the absolute UTC time.

### An old page never claims the present

**A tab left open.** The banner always ends "As of <time> · Reload for the
latest", where "Reload" is a plain link to the page itself, reachable by the
keyboard from the start. After two minutes (`statuspage.AgesAfter`) the
page's own stylesheet, with no script, swaps the emphasis by colour alone:
"Last known:" appears above the headline in the normal text colour and the
headline's words turn muted ("Last known: All systems operational"), the
banner's border and icon turn neutral, and every component's state word and
icon, and each measured-problem card's state, turn grey. The words stay:
they were the last known states. The daily bars and the posted incidents
and maintenance keep their colours, because they are dated history. Before
then "Last known:" is neither shown nor read by a screen reader, but it takes
its space from the start, so nothing the reader is on moves. It works with
reduced motion, and print shows the aged page without the reload link. There is no meta refresh: it fails WCAG (F41), loses keyboard focus
and the screen reader's place, and a refresh that meets an error page during
an outage stays on the error page.

The clock is the browser's CSS animation clock, which starts at the page's
first rendered frame. A page opened in a tab the browser freezes before it
first paints (a background tab on a phone) starts counting only when shown,
so it can look current for up to two minutes after it is resumed. "As of",
under the headline, always says when the page is from. In Chrome, a page
that has rendered keeps counting while frozen, in the background or in the
back/forward cache; other browsers and a computer's sleep are untested.

**The publisher stops.** The files then stop changing, so the serving side
(control-plane's static origin, after 12 minutes without a new `index.html`)
serves a second page instead: `statuspage.RenderUnavailable(doc)`, rendered
beside `index.html` from the same document. It reads "Status unavailable"
with the time of the last update, shows every component as "No data" with its
bars and uptime labelled as history up to then, keeps the posted incidents
and maintenance labelled "as of the last update", has no relative time and
no "since", and shows the reload link at once. `status.json` and `feed.atom`
are not changed: a consumer judges their age by `generated_at`. The age
limit is the serving side's choice; forge only renders the page.

Probes run from one region (the platform's cluster), and the page is served by
the same platform as a hosted app. A status page on Reliant static hosting goes
down when that hosting does: the files are always fresh (`no-cache`), and the
CDN keeps no stale copy to serve through an outage (Google Cloud CDN ignores
`stale-if-error`).
