# Runbooks — reliant

What to do when something in reliant goes wrong: what an alert means, how to
diagnose it, what fixed it last time. Every `*.md` here except this README is
a runbook page. This README is the team's conventions page: forge wrote it once
and never touches it again, so edit it to say how your team writes runbooks.

## Pages

A page is markdown with YAML frontmatter:

```markdown
---
name: alerts/error-rate
description: ServiceErrorRateHigh — over 5% of a service's requests failed.
kind: alert
binds:
  alerts: [error-rate]
links: [services/orders]
---

# ServiceErrorRateHigh

…
```

- `name` is the page's identity, a slash path unique in the project.
  `description` is one line: what the index shows, and what an agent reads to
  decide whether to open the page.
- `kind` is `alert`, `service`, `dependency` or `page` (anything else: a
  procedure, a design note, a postmortem).
- `binds` says when the page applies: `alerts` (an alert rule ID or name),
  `services` (a `service.name` or a frontend's name), `issues` (an issue ID or
  fingerprint), narrowed by `envs`. A page with no binding is reached by its
  links.
- `links` and `[[name]]` in the body link to other pages. A link to a page
  that does not exist yet is allowed: it marks a page worth writing.
- Who wrote a page and whether it was reviewed are never frontmatter: a page
  here is reviewed by the PR that merges it.

## Generated pages

`forge generate` writes `alerts/<id>_gen.md` for each built-in alert,
`services/<name>_gen.md` for each service and frontend, and
`dependencies/<name>_gen.md` for the database, each adapter and each system
declared with `forge.Telemetry`. Do not edit a `_gen.md`: forge rewrites it,
and a hand-edit is refused as drift. To change one, copy it to the same name
without `_gen` (`alerts/error-rate_gen.md` -> `alerts/error-rate.md`), delete
the two comment lines under its frontmatter (forge's "Code generated" banner
and its `forge:hash` line), and edit the copy; its presence tells forge to stop
writing the generated twin. Every
other file here is yours, and forge never writes or deletes it.

## Reading them

`forge runbook index` lists every page with its description and bindings;
`forge runbook show <name>` prints one; `forge runbook resolve --alert <id>
--service <name> --env <env>` returns the pages that apply to an alert. The
`observability/runbooks` skill (`forge skill load observability/runbooks`) is
how an agent writes and keeps these pages.

## Where to look

- **Hosted envs:** in the forge console (https://app.reliantlabs.io), **Apps →
  reliant**, then an environment's **Observability** tab: its dashboards,
  traces, logs and the alerts that fired.
- **Locally:** `forge env up dev` runs ClickStack. Open the **HyperDX UI** it
  lists under _Compose services_; search Logs or Traces by `ServiceName` (the
  workload name), `TraceId`, or a log attribute such as `procedure`.
- **Dashboards:** `deploy/observability/dashboards/`, generated from your
  services (that directory's README says how to customize one).
- **Alerts:** the built-in rules are listed in
  `deploy/observability/alert-defaults_gen.json`; your own rules, the tuning of
  the built-ins and the routing are `forge.Alerts` on each env's
  `forge.Observability` in `deploy/kcl/<env>/main.k`.
- **The env itself:** `forge env status <env>`: the bound release, rollout,
  health and ledger.

## Conventions

Write here what only your team knows: who owns what, how to page a person, the
order you check things in, and where postmortems go.
