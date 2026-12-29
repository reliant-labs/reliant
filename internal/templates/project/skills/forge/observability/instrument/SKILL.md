---
name: observability/instrument
description: Instrument code forge did not build, in any runtime, so `forge obs` lights up — the attribute contract issues, release health and product events read (service.name, service.version, deployment.environment.name; SERVER spans named by route; issues from ERROR log records grouped by error.group, else code.function.name + message template + exception.type), the four tiers (traces → issues → release health → events), the per-runtime guides (Node/Bun, Deno, Python, Ruby, JVM, .NET, PHP, Go, Swift, Android, React Native, Supabase Edge, Cloudflare Workers), the relay a mobile app needs, a fetch-only OTLP/JSON log sender, and how to verify.
emit: both
applies: any
---

# Instrument any runtime for `forge obs`

`forge obs init` (`observability/monitoring-only`) gives an env, an ingest token
and the `OTEL_*` variables. This skill is the other half: what the app must
send so that every `forge obs` view works, runtime by runtime. Nothing here is
forge-specific code; it is the OpenTelemetry SDK of the runtime, configured to a
contract.

| Runtime | Load |
|---|---|
| Node.js, Bun (Express, Fastify, Nest, Next.js API routes) | `observability/instrument/node` |
| Deno (Deno Deploy, Fresh, Hono on Deno) | `observability/instrument/deno` |
| Python (Django, Flask, FastAPI, Celery) | `observability/instrument/python` |
| Ruby (Rails, Sinatra, Sidekiq) | `observability/instrument/ruby` |
| Java, Kotlin, Scala (Spring Boot, Quarkus, Ktor) | `observability/instrument/jvm` |
| .NET (ASP.NET Core, workers) | `observability/instrument/dotnet` |
| PHP (Laravel, Symfony, Slim) | `observability/instrument/php` |
| Go, a service forge did not generate | `observability/instrument/go` |
| iOS, macOS (Swift, incl. MetricKit) | `observability/instrument/swift` |
| Android (Kotlin, Java) | `observability/instrument/android` |
| React Native, Expo | `observability/instrument/react-native` |
| Supabase Edge Functions | `observability/instrument/supabase-edge` |
| Cloudflare Workers | `observability/instrument/cloudflare-workers` |

## The tiers: stop after any of them

| Tier | The app sends | `forge obs` gains | Typical cost |
|---|---|---|---|
| 0 Traces | the SDK, auto-instrumentation, the variables | `obs status`, `obs traces`, request rate, errors and p95 per endpoint, dashboards | 10-30 min per runtime |
| 1 Issues | logs over OTLP; failures at ERROR with `exception.*` and a stable grouping key | `obs issues`, new and regressed issues; issue alerts on Reliant Cloud hosting | +10-20 min |
| 2 Release health | `service.version` = what was deployed, from CI; optionally `forge release record` | `obs check` verdicts per version, "first seen in", `obs issues --since-release` | +5-15 min |
| 3 Events | product events as INFO log records | funnels, counts, retention over `product_events` | per event |

## The contract `forge obs` reads

Verified against forge's queries (`pkg/obsquery`). Keep these names exactly.

**Resource, on every signal**

| Attribute | Read by | Set it to |
|---|---|---|
| `service.name` | every view; one per deployable | `OTEL_SERVICE_NAME`: `checkout-api`, `worker`, `ios` |
| `service.version` | release health and `obs check` (a release is judged by it), "first seen in", resolve-in-next-release | the deployed git SHA or release tag; a mobile build: `<version>+<build>` |
| `deployment.environment.name` | the env filter (a hosted env also stamps its own env id from the token) | exactly the env name given to `obs init` |
| `service.namespace` | grouping services of one project | the forge project name |

Never set `rum.sessionId` on a server's resource: a resource carrying it is read
as a browser and its errors leave the server issue list. Never set `reliant.*`:
the collector deletes those and stamps its own from the token.

**Requests (tier 0).** A request is a span of kind **SERVER**. Its **name is
the endpoint**: `obs endpoints`, per-endpoint latency and error rate key on it,
so name it by the route template (`GET /orders/:id`), never the raw path, and
never only the method. An error is a span with status ERROR; a cancelled request
(HTTP 499, or `error_class=canceled`) is counted, never as an error. Client and
internal spans are context, not requests: an app with no SERVER spans gets
`reason_code: no_request_telemetry` from `obs check`.

**Issues (tier 1).** An issue is built from **log records**, not from span
exception events: a record at ERROR or above (severity number 17+), a WARN that
carries `error_class=server`, or a record of any level carrying `issue.source`.
On a hosted env a span's recorded exception alone never makes an issue, so a
runtime whose auto-instrumentation only records exceptions on spans needs its
logs exported too. (`forge obs issues` over a local ClickStack already groups a
failed request's span exception that no log record reports; the hosted inbox
does once the control plane adopts it. The log record stays the better input:
it carries the call site and the message template.) Records with the same group key are one issue:

```
group key = error.group, when the record has one
          | code.function.name (or, when absent, the instrumentation scope name)
            + procedure + the message template + exception.type
            (+ exception.message when exception.type is empty or generic)
```

The message is normalised first (numbers, UUIDs, quoted strings, hex runs and
URLs masked), so `order 123 failed` and `order 456 failed` group together. A
record that carries its cause as a string in `error` and no `exception.type` is
further split by that cause. So per runtime, aim for: `exception.type`,
`exception.message`, `exception.stacktrace` on every ERROR record about a
caught or uncaught exception; `code.function.name` where the SDK can stamp it;
`error.group` (any stable string) to pin a failure whose derived key is wrong.
Line numbers are never part of the key.

**Product events (tier 3).** One log record at INFO, attribute `event.name` =
`product.<snake_name>`, properties as `product.<key>` (at most 32, values cut at
256 characters), plus `user.id`, `org.id`, `session.id`, `app.version` when
known. Any OTLP log record of that shape reaches `product_events`
(`observability/product-events` has the rest of the contract and the panels).
Never put an email or a name in `user.id`.

## The variables

Exactly what `forge obs init <env>` prints; most SDKs read them with no code:

```bash
OTEL_EXPORTER_OTLP_ENDPOINT=<what obs init printed>    # base URL; SDKs append /v1/traces, /v1/logs, /v1/metrics
OTEL_EXPORTER_OTLP_HEADERS=authorization=Bearer <token> # a server-side secret
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
OTEL_SERVICE_NAME=checkout-api
OTEL_RESOURCE_ATTRIBUTES=deployment.environment.name=prod,service.namespace=shop,service.version=<git sha>
OTEL_LOGS_EXPORTER=otlp                                 # tier 1, where the SDK reads it
```

Ship logs over OTLP **or** let a collector read stdout, never both, or every
line arrives twice.

## Clients: the token never ships in an app

The ingest token is a server-side secret: anyone holding it can write into the
env. A mobile app, a desktop app or a browser bundle must not embed it.

**A mobile app on Reliant Cloud gets a publishable key.** Declare it on the
env as a `forge.ClientApp` (or, for an env with no declaration to read, pass
`--platform` and `--app-id`), then ask for its endpoint:

```python
observability = forge.Observability {
    client_apps = [forge.ClientApp {name = "corewake-ios", platform = "ios", app_id = "com.corewake.app"}]
}
```

```bash
forge obs client-key prod corewake-ios          # prints https://<ingest host>/k/<key> and the /v1/* URLs
```

The app exports OTLP/HTTP to `<endpoint>/v1/traces`, `/v1/logs` and
`/v1/metrics` with **no authorization header**: the key in the path is the
credential, publishable like a Sentry DSN. It can only write into that env,
the platform stamps everything it carries with `service.name` = the app's
name and `forge.client_app`, `forge.client_app.platform`, `forge.client_app.id`
(whatever the app sent), it never reads, and it is rate-limited. Revoke a
leaked key in the console; the next `client-key` run mints the replacement,
which ships with the next build. The same app gets the same key on every run,
so CI can run it before each build. A control plane that predates app keys
answers exit 2 ("needs a newer control plane"): use a relay until it has them.
Then `forge obs builds <env> --client <app>` reads crash-free sessions, users
and exits per build, and `forge obs check <env> --client <app>` judges one
(each platform's guide below).

**Anywhere else, a relay.** An app whose telemetry goes to your own backend
(a `monitoring.endpoint` destination), a desktop app, or a control plane
without app keys sends to a **relay you run**: an OpenTelemetry Collector (the
`otel/opentelemetry-collector-contrib` image) that holds the token and
forwards. forge counts a record of unspecified severity that carries
`exception.type` (the OpenTelemetry Android `app.crash` event, Swift's MetricKit
and KSCrash diagnostics) as a crash and an issue (locally now; on Reliant Cloud
once its control plane adopts it); the `transform/crashes` processor below
makes such a record FATAL for any backend that would not.

```yaml
receivers:
  otlp:
    protocols:
      http:
        endpoint: 0.0.0.0:4318
processors:
  transform/crashes:
    log_statements:
      - set(log.severity_number, SEVERITY_NUMBER_FATAL) where log.severity_number == SEVERITY_NUMBER_UNSPECIFIED and log.attributes["exception.type"] != nil
  batch: {}
exporters:
  otlphttp:
    endpoint: ${env:RELIANT_OTLP_ENDPOINT}             # what obs init printed
    headers:
      authorization: Bearer ${env:RELIANT_INGEST_TOKEN}
service:
  pipelines:
    traces: {receivers: [otlp], processors: [batch], exporters: [otlphttp]}
    logs: {receivers: [otlp], processors: [transform/crashes, batch], exporters: [otlphttp]}
    metrics: {receivers: [otlp], processors: [batch], exporters: [otlphttp]}
```

The relay's own endpoint is public, so anyone can post to it: put it behind TLS
and a rate limit, and treat client telemetry as untrusted input (it can be
forged). Revoking the relay's token (`forge obs tokens revoke <token-id>`) cuts
every client off at once. Server-side runtimes (an edge function, a Worker)
hold the token as a secret and need no relay.

## A fetch-only OTLP/JSON log sender

For a runtime with no usable OpenTelemetry SDK (React Native's JS, a Supabase
Edge Function, a Worker without Cloudflare's export), one function is enough
for tiers 1-3: OTLP over HTTP with JSON encoding is part of the OTLP
specification, and forge's ingest accepts it. Batch, and flush before the
runtime may stop (each runtime's guide says how).

```ts
type Attr = string | number | boolean;
export const resource: Record<string, string> = {       // fill in at start-up
  "service.name": "app", "service.version": "unknown",
  "deployment.environment.name": "prod", "service.namespace": "shop",
};
const kv = (o: Record<string, Attr | undefined>) => Object.entries(o)
  .filter(([, v]) => v !== undefined)
  .map(([key, v]) => ({ key, value: typeof v === "number"
    ? (Number.isInteger(v) ? { intValue: String(v) } : { doubleValue: v })
    : typeof v === "boolean" ? { boolValue: v } : { stringValue: String(v) } }));
const queue: unknown[] = [];

export function log(severity: "INFO" | "WARN" | "ERROR" | "FATAL", body: string, attrs: Record<string, Attr | undefined> = {}) {
  if (queue.length >= 1000) queue.shift();                 // bounded: drop the oldest
  const severityNumber = { INFO: 9, WARN: 13, ERROR: 17, FATAL: 21 }[severity];
  queue.push({ timeUnixNano: `${Date.now()}000000`, severityNumber, severityText: severity,
    body: { stringValue: body }, attributes: kv(attrs) });
}
export function logError(body: string, err: unknown, group: string, fatal = false) {
  const e = err instanceof Error ? err : new Error(String(err));
  log(fatal ? "FATAL" : "ERROR", body, { "exception.type": e.name, "exception.message": e.message,
    "exception.stacktrace": e.stack, "error.group": group });
}
export async function flush(endpoint: string, headers: Record<string, string>) {
  if (queue.length === 0) return;
  const logRecords = queue.splice(0, queue.length);
  try {
    await fetch(`${endpoint}/v1/logs`, { method: "POST",
      headers: { "content-type": "application/json", ...headers },
      body: JSON.stringify({ resourceLogs: [{ resource: { attributes: kv(resource) },
        scopeLogs: [{ scope: { name: "app" }, logRecords }] }] }) });
  } catch {
    // telemetry never fails the caller; this batch is lost
  }
}
```

`log("INFO", "product.signup_completed", {"event.name": "product.signup_completed", "product.plan": "pro"})`
is a product event. JavaScript `Error` is not treated as a generic error by
forge: `exception.message` does **not** join its group key. Without an explicit
group, the body, exception type and function (or scope) determine the issue;
a fixed body can conflate unrelated `Error`s. This sender therefore requires
`group`: use a meaningful failure identity such as `checkout.charge_failed`,
not one group for all errors. A global handler can derive it from an application
stack frame (see `observability/instrument/react-native`). Never use ids or
user input in a group; stack-based groups may change across bundled releases.

## Verify, observed not assumed

```bash
forge obs status prod --service checkout-api          # listed, with a request rate (tier 0)
forge obs traces prod --service checkout-api --errors # SERVER spans named by route
forge obs logs prod 'service:checkout-api' --severity error --since 15m
forge obs issues prod --service checkout-api          # a deliberate failure appears as one issue (tier 1)
forge obs check prod --release <version> --wait       # exit 0 or 1, not 2 (tier 2)
```

A `service.version` of `unknown` or empty, or `unknown_service` as the name,
means the variables never reached the process. Two issues for one failure mean
the group key varies: add `error.group` or `code.function.name`.

## What the next rung adds

Telemetry is rung 0 of `adopt`. Next: `forge release record` after the deploy
job (`deploy/record`) turns `obs check`'s inferred marker into a recorded one;
`forge.OnExternal` (`deploy/external`) lets forge drive the existing deploy
tool and gate promotions on these verdicts.
