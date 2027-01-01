---
name: observability/instrument/deno
description: Instrument a Deno service for `forge obs` with Deno's built-in OpenTelemetry (OTEL_DENO=true) — Deno.serve SERVER spans renamed to the route template through npm:@opentelemetry/api, fetch spans, console.* exported as logs (an Error as the first console.error argument adds exception.*), service.version from CI, product events through a fetch-only sender, and the gaps (no code.function.name or error.group, every record in the `deno` scope).
emit: both
applies: any
---

# Deno

Deno 2 has OpenTelemetry built in: no SDK to install. The contract and the
tiers are in `observability/instrument`. Supabase Edge Functions run on a
different runtime: `observability/instrument/supabase-edge`.

Two paths, never both at once (every request would arrive twice): the
built-in OpenTelemetry below, configured by variables alone, or
`forge obs init --lang deno --write`, which writes `telemetry.ts`: a
`fetch`-only sender of SERVER spans named by the route you pass
(`Deno.serve(serve("/orders/:id", handler))`) and of log records with
`exception.*`, `error.group` and product events, which `console` cannot carry.
The same file runs on Deno Deploy and Supabase Edge.

## Tier 0: traces

```bash
OTEL_DENO=true
OTEL_EXPORTER_OTLP_ENDPOINT=...   OTEL_EXPORTER_OTLP_HEADERS=...   # from forge obs init: the header is a secret
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf                          # Deno's default
OTEL_SERVICE_NAME=api
OTEL_RESOURCE_ATTRIBUTES=deployment.environment.name=prod,service.namespace=shop,service.version=$GIT_SHA
```

Deno then creates a SERVER span per `Deno.serve` request, a CLIENT span per
`fetch`, runtime and HTTP metrics, and exports every `console.*` call as a
log record. **The server span is named by the method alone** (`GET`): Deno
does not know the route. forge keys endpoints on the span name, so rename it
where the router resolves the route:

```ts
import { trace } from "npm:@opentelemetry/api@1";

const ORDER = new URLPattern({ pathname: "/orders/:id" });

Deno.serve(async (req) => {
  const span = trace.getActiveSpan();
  if (ORDER.test(req.url)) {
    span?.setAttribute("http.route", "/orders/:id");
    span?.updateName(`${req.method} /orders/:id`);
    return await getOrder(req);
  }
  return new Response("not found", { status: 404 });
});
```

With Hono or Oak, do the same in a middleware that runs after routing, from the
matched route pattern. Deno configures `npm:@opentelemetry/api` itself; never
register a provider of your own.

## Tier 1: issues

Deno exports every `console.*` call as a log record (`console.error` at ERROR,
in the active span's trace), and **when the first argument is an `Error`** it
attaches `exception.type`, `exception.message` and `exception.stacktrace`
from it. So pass the error first:

```ts
try {
  await charge(order);
} catch (err) {
  console.error(err);              // ERROR record with exception.* from err
  throw err;
}
```

Every record Deno exports carries the scope name `deno` and no
`code.function.name`, and `console` takes no attributes, so the group key is
the first line of the message plus `exception.type`. Throw errors whose
message is a template (`new ChargeError("charge declined")`, the order id as a
property, not in the text) and give recurring failures their own `Error`
subclass: the class name is `exception.type`. There is no way to set
`error.group` through `console`; a failure that needs a pinned group goes
through the fetch-only sender in `observability/instrument` ("A fetch-only
OTLP/JSON log sender").

An uncaught error that ends the process is exported by Deno too.

## Tier 2: release health

`service.version` in `OTEL_RESOURCE_ATTRIBUTES` from CI (`$GITHUB_SHA`, a tag).
On Deno Deploy, set it in the project's environment variables per deployment.
Then `forge obs check <env> --wait`; `forge release record` from CI makes the
marker exact (`deploy/record`).

## Tier 3: product events

A product event needs attributes (`event.name`, `product.*`), which `console`
cannot carry. Send events with the fetch-only sender in
`observability/instrument` (`log("INFO", "order placed", {"event.name":
"product.order_placed", "product.items": 3})`), flushed with the response, or
emit them from a service in another runtime.

## Verify

`observability/instrument`, "Verify": the span names in `forge obs traces <env>
--service api` read `GET /orders/:id`, and one thrown error appears once in
`forge obs issues <env> --service api`.
