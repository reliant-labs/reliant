---
name: observability/instrument/cloudflare-workers
description: Instrument Cloudflare Workers for `forge obs` — two paths: Cloudflare's own OpenTelemetry export (an account Observability destination with the obs init endpoint and bearer header, then wrangler `observability.traces/logs.destinations`; OTLP/JSON, traces and console logs, no code, Cloudflare's attributes) and in-Worker telemetry with the fetch-only OTLP/JSON sender (exception.*, error.group, service.version from a deploy-time var, product events) flushed with ctx.waitUntil; what each leaves out.
emit: both
applies: any
---

# Cloudflare Workers

Two paths, which combine. The contract and the tiers are in
`observability/instrument`.

| Path | Gives | Costs |
|---|---|---|
| **A. Cloudflare's OTLP export** | Workers traces and logs (`console.*`) in forge, no code | the records carry Cloudflare's attributes: no `service.version` or grouping keys of yours |
| **B. In-Worker sender** | ERROR records that group well, `service.version`, product events | ~30 min |

## Path A: Cloudflare's export

1. Cloudflare dashboard → Observability → Destinations → Add destination,
   once for **Traces** and once for **Logs**: the endpoint is what
   `forge obs init <env>` printed, with `/v1/traces` or `/v1/logs` appended;
   add the custom header `Authorization: Bearer <the ingest token>` (the
   person who owns the token pastes it). Cloudflare sends OTLP over HTTP with
   JSON encoding and test-exports before saving; forge's ingest accepts JSON.
2. Name the destinations in the Worker's Wrangler configuration and redeploy:

```toml
[observability.traces]
enabled = true
destinations = ["forge-traces"]
head_sampling_rate = 1        # start unsampled; lower it once volume is known

[observability.logs]
enabled = true
destinations = ["forge-logs"]
```

Then check what arrives: `forge obs status <env>` lists the Worker under the
`service.name` Cloudflare stamps, `forge obs traces <env> --service <that
name>` shows whether its request spans are SERVER spans named usefully, and
`forge obs logs <env> --since 15m` shows the log shape. forge has not tested
Cloudflare's attribute mapping. `console.error` reaches forge as a log record;
whether it carries `exception.*` and the version is Cloudflare's choice, so
for issues and release health use path B as well. Cloudflare does not export
Workers metrics this way.

## Path B: telemetry from inside the Worker

The fetch-only sender from `observability/instrument` ("A fetch-only
OTLP/JSON log sender") in `src/telemetry.ts`:

```ts
import { flush, log, logError, resource } from "./telemetry";

export default {
  async fetch(req: Request, env: Env, ctx: ExecutionContext): Promise<Response> {
    resource["service.name"] = "edge-api";
    resource["service.version"] = env.APP_VERSION;              // a var set by the deploy job
    resource["deployment.environment.name"] = env.DEPLOY_ENV;
    const headers = { authorization: `Bearer ${env.RELIANT_INGEST_TOKEN}` };
    try {
      return await handle(req, env);
    } catch (err) {
      logError("worker threw", err, "edge-api.unhandled");
      return new Response("internal error", { status: 500 });
    } finally {
      ctx.waitUntil(flush(env.RELIANT_OTLP_ENDPOINT, headers)); // export after the response
    }
  },
};
```

```bash
wrangler secret put RELIANT_INGEST_TOKEN                     # the user pastes it
wrangler deploy --var APP_VERSION:"$GITHUB_SHA" --var DEPLOY_ENV:prod --var RELIANT_OTLP_ENDPOINT:<obs init endpoint>
```

A module-level queue lives as long as the isolate and is shared by the
requests it serves, so flushing in each request's `waitUntil` exports
everything queued so far. Scheduled (`scheduled`) and queue handlers get an
`ExecutionContext` too: flush the same way, and log an ERROR when a run fails
so it becomes an issue.

Path B gives no SERVER spans: the Worker's requests are not "endpoints" in
forge unless path A's traces provide them, and `forge obs check` reads it as
`no_request_telemetry` unless a new issue fails it.

## Tier 2: release health

`APP_VERSION` is set by the deploy that ships the code, so `service.version`
is what runs. Record it: `forge release record --env prod --version
"$GITHUB_SHA"` after `wrangler deploy` (`deploy/record`).

## Tier 3: product events

```ts
log("INFO", "signup completed", { "event.name": "product.signup_completed", "product.plan": "pro" });
```
