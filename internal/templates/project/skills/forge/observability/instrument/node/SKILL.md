---
name: observability/instrument/node
description: Instrument a Node.js or Bun service for `forge obs` — @opentelemetry/auto-instrumentations-node/register with the obs init variables (traces, HTTP metrics), logs over OTLP through the pino/winston instrumentations or forge's own initNodeTelemetry (@reliantlabs/forge-web-runtime/node, which writes exception.* and code.function.name the way issue grouping reads them), route-template span names, service.version from CI, product events, and verification.
emit: both
applies: any
---

# Node.js and Bun

The contract and the tiers are in `observability/instrument`; this is the Node
recipe. Two routes, pick one per service:

| Route | Gives | Choose it when |
|---|---|---|
| **A. OpenTelemetry auto-instrumentation** | traces and metrics for HTTP, Express, Nest, pg, redis, …; logs through pino or winston | a server framework is in use: you want request spans with no code |
| **B. forge's `initNodeTelemetry`** | logs, uncaught errors and spans in exactly the shape issue grouping reads, no metrics | a worker, a CLI or a script; or route A's error records group badly |

Both read the `forge obs init` variables. Estimate: 15-30 minutes for one
service, then about 10 per further service.

## Tier 0: traces (route A)

```bash
npm install --save @opentelemetry/api @opentelemetry/auto-instrumentations-node
```

```bash
# where the app runs (Dockerfile ENV, Helm values, the platform's env settings)
NODE_OPTIONS="--require @opentelemetry/auto-instrumentations-node/register"
OTEL_EXPORTER_OTLP_ENDPOINT=...   OTEL_EXPORTER_OTLP_HEADERS=...   # from forge obs init: the header is a secret
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
OTEL_SERVICE_NAME=checkout-api
OTEL_RESOURCE_ATTRIBUTES=deployment.environment.name=prod,service.namespace=shop,service.version=$GIT_SHA
OTEL_LOGS_EXPORTER=otlp           # tier 1: the SDK's log pipeline
```

The register hook only patches modules loaded after it, so it must come
through `--require` (or `NODE_OPTIONS`), never an `import` halfway down the
entry file. An ESM app on a recent Node also needs the loader hook its
version requires; read the package's README for the exact flag. Pin the
packages at exact versions in the lockfile like any dependency.

**Span names.** The HTTP server span is a SERVER span; with Express or another
supported router, `http.route` is the route template. Check with
`forge obs traces <env> --service checkout-api` that names read `GET /orders/:id`,
not `GET`: forge keys endpoints on the span name.

## Tier 1: issues (route A)

Ship logs over OTLP with the logger's instrumentation (both are in the
auto-instrumentations bundle): pino (v7+) and winston records are sent to the
SDK's log pipeline, with `trace_id` and `span_id` added. Then make each ERROR
record carry the grouping keys. pino's `err` does not become `exception.type`,
so log the keys yourself, or pin the group:

```js
function errorFields(err, group) {
  return {
    "exception.type": err?.name ?? "Error",
    "exception.message": err?.message ?? String(err),
    "exception.stacktrace": err?.stack,
    ...(group ? { "error.group": group } : {}),
  };
}
logger.error(errorFields(err, "checkout.charge_failed"), "charge failed");
```

Without `code.function.name` the instrumentation's scope name stands in, which
is the same for every record, so the group is the message template plus
`exception.type`: keep messages templated (`"charge failed"` with the order id
as a field, not inside the string). An uncaught exception kills the process
before route A exports it; use route B's capture, or log it in your own
`uncaughtException` handler before exiting.

Not both: with logs over OTLP, stop any agent that also ships stdout.

## Route B: `initNodeTelemetry`

`@reliantlabs/forge-web-runtime/node` (Node 22+, `@opentelemetry/api` as its
only peer) records uncaught exceptions and unhandled rejections as ERROR
records with `exception.type`, `exception.message`, `exception.stacktrace` and
`code.function.name` (the innermost application frame), the shape
`forge/pkg/observe` gives a Go service. `adopt/monitoring` has the full Express
middleware for SERVER spans.

```js
import { initNodeTelemetry } from "@reliantlabs/forge-web-runtime/node";

// Convert obs init's OTLP headers to a map (also accepts URL-encoded values).
const headers = Object.fromEntries(
  (process.env.OTEL_EXPORTER_OTLP_HEADERS ?? "").split(",").filter(Boolean).map((entry) => {
    const separator = entry.indexOf("=");
    if (separator < 1) throw new Error("Invalid OTEL_EXPORTER_OTLP_HEADERS entry");
    return [entry.slice(0, separator).trim(), decodeURIComponent(entry.slice(separator + 1).trim())];
  }),
);
const telemetry = initNodeTelemetry({
  serviceName: "billing-worker",
  serviceVersion: process.env.GIT_SHA,
  environment: process.env.DEPLOY_ENV,           // deployment.environment.name
  serviceNamespace: "shop",
  endpoint: process.env.OTEL_EXPORTER_OTLP_ENDPOINT,
  headers,                                    // includes authorization from obs init; a secret
}); // null when the endpoint is unset: the app must not depend on it

telemetry?.logger.error("invoice sync failed", { err, "error.group": "billing.invoice_sync" });
telemetry?.reportError(err);                      // a caught error, one ERROR record
```

It posts OTLP/HTTP JSON, batches with unref'd timers, and exports nothing for
metrics. Call `await telemetry?.flush()` before a script exits.

## Tier 2: release health

Set `service.version` from CI to what the deploy ships (`$GITHUB_SHA`, a tag).
That alone lets `forge obs check <env> --wait` judge each new version (its
marker is inferred from first sight); add `forge release record` after the deploy
job (`deploy/record`) for an exact one.

## Tier 3: product events

An INFO record with `event.name: "product.<name>"` and `product.*` properties.
Route A with pino uses an object-first signature:

```js
logger.info({ "event.name": "product.order_placed", "product.items": 3, "user.id": userId }, "order placed");
```

Route B uses a body-first signature (unlike pino above):

```js
telemetry?.logger.info("order placed", { "event.name": "product.order_placed", "product.items": 3, "user.id": userId });
```

## Bun

Bun runs most of route A, but `--require` hooks and module patching are not
Node's, so verify that request spans actually arrive before relying on them
(`forge obs traces`). Route B needs only `fetch`, timers and
`AsyncLocalStorage`, which Bun provides; check its spans' parentage the same
way. Neither route is tested by forge on Bun.

## Verify

`observability/instrument`, "Verify". Specifically for Node: an exception
thrown on purpose in a request appears in `forge obs issues <env> --service
checkout-api` once, with its type in the title.
