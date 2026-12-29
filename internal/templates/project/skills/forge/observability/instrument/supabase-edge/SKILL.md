---
name: observability/instrument/supabase-edge
description: Instrument Supabase Edge Functions for `forge obs` — two paths: Supabase Log Drains (Pro, Team and Enterprise plans; OTLP http/protobuf to the obs init endpoint with the bearer header; every Supabase log, no code, attributes Supabase's) and in-function telemetry with the fetch-only OTLP/JSON sender (exception.*, error.group, product events, service.version from a deploy-time secret) flushed with EdgeRuntime.waitUntil; why Deno's OTEL_DENO path does not apply, and what forge sees of Postgres and pg_cron.
emit: both
applies: any
---

# Supabase Edge Functions

Edge Functions run on Supabase's edge runtime, which is Deno-compatible but
is not the Deno CLI: Supabase documents no way to point Deno's built-in
OpenTelemetry (`observability/instrument/deno`) at your own endpoint. Two paths
work today, and they combine. The contract and the tiers are in
`observability/instrument`.

| Path | Gives | Costs |
|---|---|---|
| **A. Log Drain** | every Supabase log (Edge Function invocations and console output, Postgres, Auth, Storage, Realtime) in `forge obs logs`; no code | a Pro, Team or Enterprise plan; the records carry Supabase's attributes, not forge's contract, so grouping and release health are weak |
| **B. In-function sender** | ERROR records that group well, `service.version`, product events | ~30 min; a small file shared by the functions |

## Path A: a Log Drain to forge

In the Supabase dashboard, Project Settings → Log Drains, add an
**OpenTelemetry (OTLP)** drain:

- endpoint: what `forge obs init <env>` printed as `OTEL_EXPORTER_OTLP_ENDPOINT`, with `/v1/logs` appended;
- protocol `http/protobuf` (the only one Supabase offers), gzip on;
- header `Authorization: Bearer <the ingest token>` (the person who owns the token pastes it).

Then check what arrives before relying on it: `forge obs status <env>` lists the
`service.name` values the drained records carry, and `forge obs logs <env>
--since 15m` shows their shape. forge has not tested Supabase's attribute and
severity mapping; an ERROR from a drained function becomes an issue only if it
arrives at severity ERROR, and it groups by whatever scope and message it
carries.

## Path B: telemetry from inside the function

`forge obs init --lang deno --write` writes a ready `supabase/functions/_shared/telemetry.ts`
(SERVER spans too, flushed with `EdgeRuntime.waitUntil`; it reads the `OTEL_*` names).
Or put the fetch-only sender from `observability/instrument` ("A fetch-only
OTLP/JSON log sender") in `supabase/functions/_shared/telemetry.ts` and wrap each handler:

```ts
import { flush, log, logError, resource } from "../_shared/telemetry.ts";

resource["service.name"] = "edge-orders";                   // one per function, or one for all
resource["service.version"] = Deno.env.get("APP_VERSION") ?? "unknown";
resource["deployment.environment.name"] = Deno.env.get("DEPLOY_ENV") ?? "prod";

const ENDPOINT = Deno.env.get("RELIANT_OTLP_ENDPOINT")!;
const HEADERS = { authorization: `Bearer ${Deno.env.get("RELIANT_INGEST_TOKEN")}` };

Deno.serve(async (req) => {
  try {
    const res = await handle(req);
    if (res.status >= 500) log("ERROR", "orders request failed", { "http.response.status_code": res.status });
    return res;
  } catch (err) {
    logError("orders handler threw", err, "edge.orders.unhandled");
    return new Response("internal error", { status: 500 });
  } finally {
    EdgeRuntime.waitUntil(flush(ENDPOINT, HEADERS));      // export after the response, before the instance stops
  }
});
```

```bash
supabase secrets set RELIANT_OTLP_ENDPOINT=... RELIANT_INGEST_TOKEN=... DEPLOY_ENV=prod   # the user places the token
supabase secrets set APP_VERSION="$GITHUB_SHA" && supabase functions deploy orders           # in the deploy job
```

`EdgeRuntime.waitUntil` keeps the instance alive until the export finishes
without delaying the response; a `flush` awaited before returning would add
the export to every request's latency. Local `supabase functions serve` stops
instances after each request unless `supabase/config.toml` sets
`[edge_runtime] policy = "per_worker"`.

What path B does not give: SERVER spans. A function's requests are not
"endpoints" in forge, so `forge obs check` reads it as `no_request_telemetry`
unless a new issue fails it. If request rates matter, log one INFO record per
request with its route and status and chart them with a dashboard panel.

## Tier 2: release health

`APP_VERSION` is set in the same job that deploys, so `service.version` is
what runs. Record the deploy: `forge release record --env prod --version
"$GITHUB_SHA"` after `supabase functions deploy` (`deploy/record`). Then
`forge obs issues <env> --since-release <sha>`.

## Tier 3: product events

```ts
log("INFO", "order placed", { "event.name": "product.order_placed", "product.items": items.length, "user.id": userId });
```

`user.id` is the Supabase Auth user id (the JWT `sub`), never an email.

## Postgres and scheduled jobs

forge does not read Supabase's Postgres metrics. Path A carries Postgres logs;
for metrics, Supabase's Metrics API is a Prometheus endpoint outside forge.
A `pg_cron` job that fails writes to Postgres' own log, which path A drains.
A job that calls an Edge Function can log an ERROR through path B when it
fails, which becomes an issue. In an env `forge env deploy` deploys (not a
monitoring-only one), a `forge.Heartbeat` per job catches one that silently
stops running: the job checks in after its statement, and `HeartbeatMissed`
fires when it does not (`observability/heartbeats`).
