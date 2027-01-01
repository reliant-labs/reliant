---
name: observability/product-events/any-source
description: Product events from any source (a Swift or Kotlin app through a relay, a Supabase or Cloudflare edge function, any backend over OTLP logs) and the env's product-analytics ceiling the platform enforces at ingest for all of them — forge.ProjectAnalytics.mode (identified, full, aggregate, off) and properties, what aggregate deletes (user, session and visitor ids, client address, unlisted properties) from logs, spans and metrics, how frontends are capped, and the refusal when a control plane does not enforce it.
---

# Product events from any source, and the env's privacy ceiling

The contract above is plain OTLP, so a product event can come from anything
that exports OTLP logs to the env: a Swift or Kotlin app, a Supabase or
Cloudflare edge function, a Python job, a Rails or Node backend. Send one log
record per event at INFO with `event.name = "product.<name>"` and the
attributes in the table, `app.client` naming the source (`ios`, `edge`,
`backend`, ...). Each `observability/instrument/<runtime>` skill has the
recipe ("Tier 3: product events"); an app never holds the ingest token, so
its events go through a relay (`observability/instrument`, "Clients").

Whatever the source, the environment sets the most it stores, with `mode` on
`Observability.analytics` (an env document: `observability.analytics.mode`):

```kcl
observability = forge.Observability {
    analytics = forge.ProjectAnalytics {
        mode = "aggregate"
        properties = ["error_code"]
        counts = [forge.Count {id = "sync-failures", event = "sync_failed", group_by = ["error_code", "screen"]}]
    }
}
```

| mode | stored |
|---|---|
| `identified` (default) | what the sources send |
| `full` | as identified; a frontend may also persist a consented visitor id |
| `aggregate` | counts with no person behind them: every `user.*` / `enduser.*` attribute, `userId`, `session.id`, `visitor.id` and `client.address` is deleted from the env's logs, spans and metrics before anything is stored (so an error is not stored with a user id either), and every product property not kept; visitors are counted only by the platform's daily edge hash |
| `off` | no product event; identifiers deleted as for aggregate |

- **Enforced at ingest, not in the client.** The platform applies the mode to
  every record of the env whatever sent it, so a misbehaving or old client
  cannot store more than the env allows. It is recorded in the release shape
  (`observability_policy.analytics`); a deploy or `forge obs init` that
  declares `aggregate` or `off` to a control plane that does not advertise
  `enforces-analytics-privacy` FAILS, rather than store what it forbids.
- **Which properties survive `aggregate`:** those in `properties`, plus every
  count's `group_by` and every funnel step's `where` key (the project's and
  the frontends'), so the dashboards keep working. `properties` is refused
  under any other mode. List keys without the `product.` prefix.
- **What an `aggregate` env may keep** is what the platform keeps, checked
  where the env is declared (the KCL render, or an env document's lowering),
  never discovered at ingest:
  - at most **200** distinct properties in all (the declared ones, every
    group_by and every where key, each counted once); `properties` itself
    lists at most 50;
  - each key up to 128 letters, digits, `_`, `.`, `:` and `-`, **starting
    with a letter or digit**, and **not** starting with `product.`.

  A count's `group_by` and a funnel step's `where` key may start with `_` or
  `.` (or be `product.`-prefixed) in an `identified` or `full` env, which keeps
  every property; under `aggregate` the same key is refused with the keys
  named (`the platform cannot keep _variant: ...`). Rename the prop where
  `track()` sends it and where the dashboards read it. A ceiling the platform
  could not keep would otherwise be held to `off`, storing no product event.
- **Frontends are capped at it.** A frontend's own `forge.Analytics.mode` (`observability/product-events`)
  renders as the lower of the two: an `aggregate` env runs a `full` frontend's
  browser as `aggregate`.
- **What it does not do:** it does not rewrite log bodies or span names, so
  keep identifiers out of message text; the platform's per-tab browser session
  (`rum.sessionId`) and an `org.id` are kept; user counts read zero in an
  aggregate env, by design (visitors still count by the edge hash).
  The platform is Reliant's hosted ingest: telemetry an env sends to its own
  `destination` (a self-hosted backend) is not rewritten by forge's
  collectors.

