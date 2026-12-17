---
name: observability
description: Observability — the local ClickStack (HyperDX) forge env up runs by default, forge env status runtime checks, querying logs/traces/metrics, dashboards, site speed.
---

# Observability

Every Forge project ships a full observability stack for the dev loop: **ClickStack** (ClickHouse, the HyperDX UI and an OTLP collector) as the `clickstack` service in `docker-compose.yml`. It is **on by default**: `forge env up dev` starts it and lists the **HyperDX UI** under **Compose services**.

It is one container (HyperDX's no-auth *local mode* image), ~0.8 GB resident. Every port is published on `127.0.0.1` only; ClickHouse is not published and runs behind a generated dev-only user, not the passwordless `default`.

## How the data gets there

| Signal | Path |
|---|---|
| Traces, metrics | Host processes started by `forge env up` get `OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:<port>` and `OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf` and push OTLP/HTTP to the collector. Compose services use `http://otel-collector:4318`. The app never learns the backend, only the standard variables. |
| Profiles | The runtime profiles itself and **pushes** OTLP profiles to `OTEL_EXPORTER_OTLP_PROFILES_ENDPOINT`, which the env's declaration (`profiles_port`) points at the `otel-profiles` collector. See *Continuous profiles*. |
| Logs | The collector tails `.forge/logs/<env>/<service>.log` — the files `forge env up` already tees every host process into — parsing the runtime's JSON lines. `service.name` is the file name (the workload name); `trace_id` / `span_id` become the log's trace link. This is the **one** local log path (the runtime does not also export logs over OTLP). The pipeline is `deploy/observability/otel-collector.yaml` — yours to edit. |

A value you set yourself (shell, `config.k`, a workload's `env`) wins: `forge env up` fills `OTEL_EXPORTER_OTLP_ENDPOINT` and `_PROTOCOL` as a pair, only when neither is set. Frontend dev servers get the endpoint (for their `/_otel` proxy) and the env name; `frontend_*.log` is not tailed, as the browser SDK ships the console.

**To turn it off**, set `_observability = False` in `deploy/kcl/dev/main.k`: no container starts and no endpoint is exported. Trace context still propagates. Profiles go with it (see *Continuous profiles*).

An app forge does not deploy, any language: `observability/monitoring-only`.

A system forge did not build (Helm, an image, raw Manifests) declares all it emits in one `forge.Telemetry`: `observability/third-party`.

**To send it somewhere else**, declare a destination: local ClickStack is just the default one. A `forge.Observability` on the Bundle names an OTLP endpoint, a headers *secret reference*, which signals, and sampling; forge renders the collector for the runtime (a compose forwarder locally, a node-agent DaemonSet on a cluster) and apps are unchanged. Depth: `forge skill load observability/destination`.

## forge env status — the runtime checks

Verify the entire observability pipeline is working:

```bash
forge env status dev                    # Table + every runtime check
forge env status dev --signal traces    # Check only traces
forge env status dev --signal metrics   # Check only metrics
forge env status dev --signal logs      # Check only logs
forge env status dev --signal profiles  # Check only pprof
forge env status dev --signal app       # Check only /healthz + /readyz
forge env status dev --json             # Machine-readable output
forge env status dev --verbose          # Show evidence for passing checks
```

Checks: compose infra, app health, pprof (and that the process answering it IS
the app), traces, metrics (gauge, sum and histogram) and logs from the last 15
minutes in ClickHouse, each naming the services that sent them, and Delve.

They read ClickHouse itself (`docker compose exec` into `clickstack`, with its
own credentials), so a pass means rows are in the store, not that a UI answers.
With ClickStack off they SKIP and say so.

**Runtime checks use `forge env status`, not `forge doctor`.** Status renders
the environment's KCL and overlays bound ports; doctor checks project structure
and takes no `--env`. Missing runtime evidence is **UNDETERMINED** (`?`), not
PASS or SKIP. Run status after `forge env up dev` before investigating.

**The runtime checks verify the telemetry pipeline, NOT app-flow correctness.** They (like `forge env smoke`) are green when containers, endpoints, and signal ingestion are healthy — they can be green while the actual app flow is broken (e.g. a cross-cluster dial failing). To prove an app-flow invariant holds, use a declarative, exit-coded app-health assertion (model: a project `doctor:<flow>` task) plus a full `task test:e2e`. They tell you observability works; they do not certify the app does.

## Accessing HyperDX

`forge env up dev` and `forge env status dev` list the **HyperDX UI** URL under **Compose services** (its port is declared once in `deploy/kcl/dev/main.k`, `_hyperdx_port`, default 8180). There is no sign-in. Three sources are pre-created — **Logs**, **Traces**, **Metrics** — so search works on first open.

### Dashboards

HyperDX dashboard JSON dropped into `deploy/observability/dashboards/` is loaded automatically, within about 15 seconds and without a restart (HyperDX's file provisioner, `DASHBOARD_PROVISIONER_DIR`). A provisioned dashboard is read-only in the UI and replaced by name on the next load: edit the file, not the browser copy. A dashboard you build by hand in the UI is separate and never overwritten. `forge generate` writes an overview, a dashboard per deployed process/role and a frontend dashboard into it as `*_gen.json`; every other file there is yours. Depth, and how to override a generated one: `observability/dashboards`. A hosted environment also gets the built-in product analytics (the Overview's Traffic and Users sections, and the Product overview, Users, Product and Acquisition dashboards) with no code: `observability/product-analytics`; and the **AI hub** (the AI group: runs, model calls, tokens, errors and tools by workflow, model, provider and user, from OpenTelemetry GenAI spans that `pkg/observe/genai` emits): `observability/ai`.

**Alerts** are declared in KCL, not in HyperDX: `forge.AlertRule` (a native ClickHouse SQL `expr`; every returned row is a firing instance), `forge.AlertRoute` (labels to a receiver name) and `forge.AlertDefault` (tune or disable the generated defaults: telemetry, customer-metadata and platform), under `forge.Observability.alerts`. Render refuses a malformed rule; the resolved rules land in the release shape for the control plane to evaluate. Depth: `observability/alerts`. Uptime checks of a hosted env: `observability/uptime`.

## Querying Logs

In HyperDX → Search → Logs, filter on the service (the workload name), severity, or any attribute the log line carried:

```
ServiceName:api SeverityText:error
ServiceName:api LogAttributes.procedure:"/services.users.v1.UsersService/Create"
TraceId:abc123
```

Logs are structured JSON with consistent attribute keys (`procedure`, `request_id`, `trace_id`, `duration_ms`, `user_id`, `status`, `code`, `error_class`). Emit the same attribute keys from your own log sites so dashboards stay queryable. A line that is not JSON (air's rebuild output, a panic) is kept as plain text under the same service.

Or ask from the shell, one JSON document per command (`forge obs status`, `issues`, `logs`, `trace`, `endpoints`, `query --sql`; local ClickStack or, hosted, the control plane). Depth: `observability/query`.

```bash
forge obs logs dev --service api --severity error --json
```

## Error levels: who has to act

A log level is a routing decision: ERROR is what alerts match, what a log
forwarder sends, what a post-deploy log gate fails on. So forge sets the level
of every error record from **fault attribution** — `svcerr.Classify(err)` —
not from how the call site spelled its log line:

| `error_class` | what it means | example | level | pages (ERROR → alerts) |
|---|---|---|---|---|
| `server` | our system failed, or cannot tell that it did not | Internal, Unknown, DataLoss, Unavailable, any unrecognised error; DeadlineExceeded when **the server's own deadline** expired (`deadline=server`) under `serverkit.Deadline{ExpiryIsError: true}` | ERROR | yes |
| `server` | server-side, but "retry", not "page" | DeadlineExceeded (`deadline=server` by default, `deadline=caller`, or origin unknown), Aborted, Unimplemented | WARN | no |
| `user` | the caller or user must act; the system behaved correctly | InvalidArgument, NotFound, AlreadyExists, PermissionDenied, Unauthenticated, FailedPrecondition (InsufficientBalance, Expired), OutOfRange, ResourceExhausted (PlanLimit), or `svcerr.WithClass(err, svcerr.ClassUser)` | INFO (`observe.WithUserErrorLevel`) | no |
| `canceled` | one end went away: the caller, or this replica draining for a rollout | `context.Canceled`, CodeCanceled, `svcerr.ErrServerDraining` / `svcerr.Draining(…)` | same as `user` | no |

**Whose deadline.** A `DeadlineExceeded` record says whose deadline ran out,
in `deadline`. `server` means the chain's Deadline slot (`serverkit.Deadline`:
30s per unary rpc by default, per rpc from `(forge.v1.method).timeout`)
expired: the server could not finish in the time it allows itself. It is
WARN by default, a retryable server failure, so `forge obs issues` still
groups it. A service where a call needing longer than its budget is a fault
someone must fix — it fails every retry the same way — opts in with
`serverkit.Deadline{ExpiryIsError: true}`: the record keeps
`deadline=server` and is logged at ERROR, so it pages and counts against
release health. `caller` means the caller's own deadline
(`Connect-Timeout-Ms`, `grpc-timeout`) expired first: the caller's choice,
WARN either way. A client that hung up is a cancellation, not a deadline.

**Issues are wider than ERROR.** `forge obs issues` groups every ERROR record
and every WARN server failure (`error_class=server`, except `deadline=caller`),
so a retryable server failure is still something to triage. What counts as an
*error* (error counts, `forge obs check`'s new issues, ERROR alerts) stays
ERROR-only.

A drain is also an **expected outcome** in every logging layer without being
declared: a call this replica ended because it is shutting down (a stream's
`Unavailable("gateway draining")`) is written like a success, with
`expected=true`, never at ERROR. See `services/shutdown`.

Nothing is hidden: a user error is still written, with `error`,
`error_class=user` and `code`, at a level production keeps — it just stops
claiming to be an incident. Its volume stays countable: the RPC error counter
(and `<pkg>.errors` on the component chain) carries `error_class` and `code`.

A failed call's server span follows the class too (OK for `user` and
`canceled`, Error for `server`). Where the policy applies (the RPC edge, the
component chain, every hand-written `logger.Error`), wrapping a log forwarder,
and marking an error `svcerr.WithClass` or `observe.WithErrorClassifier`:
`observability/error-levels`.

Server faults carry a bounded stack: `observability/error-stacks`.

## Querying Traces

In HyperDX → Search → Traces, filter by:
- Service name (the workload name)
- Trace ID (from log lines — a log with a `TraceId` links to its trace)
- Duration range
- Status code

Trace IDs are injected into every log line written with a span-bearing context, connecting logs to traces.

## The environment contract

Apps never learn the collector's backend. The platform renders the standard OpenTelemetry variables, and `forge/pkg/observe` obeys them:

| Variable | Meaning |
|---|---|
| `OTEL_EXPORTER_OTLP_ENDPOINT` | base URL of the collector (host processes `http://127.0.0.1:4318`) |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `http/protobuf` (default, 4318) or `grpc` (4317) |
| `OTEL_EXPORTER_OTLP_HEADERS` | `k=v,k2=v2`, e.g. `authorization=<key>`; per-signal `OTEL_EXPORTER_OTLP_{TRACES,METRICS,LOGS}_{ENDPOINT,PROTOCOL,HEADERS}` override it |
| `OTEL_EXPORTER_OTLP_HEADERS_FILE` | path to a file in the same `k=v,k2=v2` format (a newline also separates pairs), **re-read while the process runs**; per-signal `OTEL_EXPORTER_OTLP_<SIGNAL>_HEADERS_FILE` overrides it. See "Rotating a credential" below |
| `OTEL_SERVICE_NAME` | wins over the compiled-in service name (the caller's default is only a fallback) |
| `OTEL_RESOURCE_ATTRIBUTES` | merged into the resource; carries `deployment.environment.name=<env>` |
| `OTEL_SDK_DISABLED=true` | every export off |
| `OTEL_LOGS_EXPORTER=otlp` | the explicit switch for OTLP logs (off by default) |
| `OTEL_PROFILES_EXPORTER=none` | turns continuous profiling off (the runtime profiles whenever an endpoint is set); the declaration renders it wherever profiles are off (`observability/profiles`); typed equivalent `observe.Config.ProfilesDisabled` |
| `FORGE_PROFILES` / `FORGE_PROFILES_HEAP_INTERVAL` / `FORGE_PROFILES_CPU_INTERVAL` / `FORGE_PROFILES_CPU_DURATION` | which profiles are captured (`cpu,heap` by default; `alloc`, `goroutine`, `mutex`, `block` are opt-in; `none` for nothing), the heap cadence (`2h` by default), the capture cycle (`5m`, at least `30s`) and the CPU window (`5s`, at most half the cycle). A workload's `profiling` block renders them; typed equivalent `observe.Config.Profiles`, which they win over (`observability/profiles`) |
| `OTEL_EXPORTER_OTLP_PROFILES_ENDPOINT` | where profiles go: a FULL URL used as given (`http://127.0.0.1:4328/v1development/profiles`). Unset, profiles follow the base endpoint and gain `/v1development/profiles`. Headers, protocol, timeout and compression follow the per-signal `OTEL_EXPORTER_OTLP_PROFILES_*` variables |

`Config.OTLPEndpoint` (the typed `otlp_endpoint` config field) overrides the endpoint variables; protocol and headers always come from the environment. With no endpoint nothing is exported, but `/metrics` still works and the W3C TraceContext+Baggage propagator is **always** installed, so `traceparent` is honoured and forwarded regardless. With export on, Go runtime metrics are recorded too.

**Rotating a credential without a restart:** point `OTEL_EXPORTER_OTLP_HEADERS_FILE` at a mounted Secret volume (never `subPath`); every signal re-reads it per request. Precedence, failure behaviour and the overlap procedure: `observability/destination`, "Rotating a credential without a restart".

### Logs: exactly one shipping path

The server writes JSON lines to stdout, each with the process `resource` (`observability/destination`); `InfoContext` with a span adds `trace_id`/`span_id`. Locally a collector reads the `.forge/logs/<env>/*.log` files; on a cluster a node agent reads container logs. The OTLP logs exporter (`OTEL_LOGS_EXPORTER=otlp`) does not replace stdout and is **mutually exclusive with file/stdout collection** — turn it on only where no agent collects the same stream, or every line ships twice.


## Continuous profiles

Every process with an OTLP endpoint profiles itself (`pkg/observe`): a 5s CPU profile every 5 minutes and a live-heap snapshot every two hours (allocation, goroutine, mutex and block profiles are opt-in per workload), **pushed** over OTLP to the `otel-profiles` collector, which writes them into ClickStack's ClickHouse. On by default with the local ClickStack; elsewhere `signals.profiles` on the env's `forge.Observability` governs it. HyperDX draws no flamegraphs: `forge obs profile --service api -o api.pb.gz`, then `go tool pprof -http=: api.pb.gz`. The same CPU profiles drive profile-guided builds: `forge pgo pull --env prod` writes `cmd/<bin>/default.pgo`, which you commit. Depth (defaults, cost, tables, trace links, SQL, PGO): `forge skill load observability/profiles`.

## Resource identity

`service.name`, `service.version` and `service.instance.id` come from `observe.Config`. Everything else on the OpenTelemetry resource comes from the standard `OTEL_SERVICE_NAME` and `OTEL_RESOURCE_ATTRIBUTES` environment variables, which the SDK merges in (`resource.WithFromEnv`) and which win over the `Config` values. The deployment environment is the **forge env name** (`dev`, `staging`, `prod`): the platform renders it as `OTEL_RESOURCE_ATTRIBUTES=deployment.environment.name=<env>`. It is deliberately not the app's `environment` config field, which is a CORS/HSTS mode switch and reads `production` in both staging and prod.

## Querying Metrics

In HyperDX → Search → Metrics (or a chart tile), pick the metric by name. The RPC edge is measured by the otelconnect server interceptor: `rpc.server.call.duration` (histogram, attributes `rpc.method` — the full `pkg.Service/Method` — and `rpc.response.status_code`, `OK` or the upper-case Connect code such as `NOT_FOUND`). Other series the app exports: `db.sql.*` / `go.sql.*` for the DB pool and queries, and `<pkg>_calls` / `<pkg>_errors` / `<pkg>_duration` for the per-package in-process method metrics (component chain). Every series carries `ServiceName`.

**Declare your own metrics** in `internal/metrics/metrics.go`: each is declared (name, type, UCUM unit, description, attribute keys, stability, `since`), an undeclared attribute panics under `ENVIRONMENT=development` and is dropped (counted on `forge.metrics.rejected_attributes`) elsewhere, and the declarations are the schema (`<bin> metrics schema --json`, `GET /debug/metrics/schema`, `forge obs metrics declared [--binary|--url]`, which `--dashboard` draws the Custom metrics dashboard from; `forge build` writes `bin/observability/metrics-schema.json` into the release). A per-tenant or per-job value is a `KeyedGauge` you `Set` and `Delete`, never a plain gauge, whose last value is exported forever. Gauges, observable callbacks, `Describe`: `observability/metrics`. In an older project `forge generate` births `cmd/<bin>/cmd/metrics.go` and `internal/metrics/metrics.go` when absent.

## In-process component observability (the middleware chain)

Forge instruments three boundaries: the RPC edge (the interceptor chain built
by `serverkit.NewChain` in `cmd/<bin>/cmd/serve.go`: one span, one metric sample and
one log record per RPC), every internal component→component call (a
generated `middleware_gen.go` decorator routed through the owned
`observe_chain.go` seam), and the ORM (`pkg/orm` registers the `bunotel` hook,
so each query is a child span). Every contract package is decorated by default.
Success-log sampling and opting a component out: `observability/component-chain`.
A component span is named `<pkg>.<Method>` (newer decorators add `forge.op`,
`code.function.name`, `code.file.path`): `forge obs ops` ranks them with the
RPCs, and `forge obs blast-radius` maps a diff to them (`observability/query/ops`).

## Audit log

Every RPC already writes a structured audit record to your logs (`log_type=audit`, message `audit.event`, from `fmw.AuditInterceptor`, the default `Audit` slot of `serverkit.NewChain`). For a DB-persisted audit trail you can query and page through (a compliance record, an admin `ListAuditEvents` RPC) on `forge/pkg/audit`: `observability/audit-log`.

## Outbound instrumentation

- **Plain HTTP downstreams**: pass `infra.DefaultClient()` (providers.go) as
  the adapter's `Deps.HTTPClient` — a fresh client over the shared
  otelhttp-instrumented transport (client spans + W3C propagation + 30s
  timeout). The compose site wires any `HTTPClient *http.Client` Deps field
  to it automatically. If your providers.go predates `DefaultClient`, add the
  method + the `httpBase = otelhttp.NewTransport(http.DefaultTransport)`
  line from a fresh scaffold.
- **Connect clients** (a service split out of the binary): build the stack
  with `observe.NewClientStack` (forge/pkg/observe) — otelconnect client
  interceptor, request-ID forwarding, timeout — then
  `genconnect.NewXClient(stack.HTTPClient, baseURL, stack.ClientOptions...)`.

- **Model calls, agent turns, tool calls, workflow runs**: `pkg/observe/genai`
  spans (OTel GenAI conventions plus `forge.ai.*`), which the AI hub reads and
  the sampler never drops: `observability/ai`.

## Keeping a request in one trace

`forge lint` gates on the places app code cuts a trace: a log call that drops
the `ctx` in scope, a raw `*http.Client` or `sql.Open`, a contract built
without its decorator. `forge lint --tracing` runs them alone, and with
`--fix` rewrites the log calls and the constructions: `observability/tracing-lint`.

## Opting out (hosted observability is opt-out)

Observability is ON by default for every deployed env, and you can switch off
all of it or any category. **Disabled data is never collected or stored, so it is
never billed.** (Daemons are not metered for observability; deployments are.)

```kcl
observability = forge.Observability {enabled = False}        # everything

observability = forge.Observability {                        # per category
    signals = forge.ObservabilitySignals {logs = False, metadata = False}
}
```

| Category (`signals.<x>`) | What stops |
|---|---|
| `traces`, `metrics`, `logs`, `profiles` | the app's SDK exporter: `OTEL_<SIGNAL>_EXPORTER=none` |
| `metadata` | **customer metadata**, collected by the platform's node agent without the app's help: pod CPU/memory against limits, restarts and last exit reason, Kubernetes events, image and version |
| `browser` | the frontend SDK: `OTEL_ENDPOINT=off` in every frontend's runtime config (and its build variable), over anything you set |
| `edge` | hosted sites' CDN log; `retention.edge_days` |

**Session replay is the one opt-IN category**, per frontend:
`telemetry = forge.BrowserTelemetry {replay = True}` renders its
`OTEL_REPLAY = "true"` and opts the env in, so the platform keeps the events
(browser logs of scope `rum.rr-web`); the shape records
`observability_policy.opt_in = ["replay"]` (and the rendered
`signals.replay`). There is no env-wide replay switch to declare.

`enabled = False` renders `OTEL_SDK_DISABLED=true` on every workload plus the
browser and edge switches. Author-set `OTEL_*` values still win.

The resolved opt-out is recorded in the release shape as
`observability_policy: {enabled, disabled: [...]}` (omitted when you opt out of
nothing). The platform enforces it **at the source**: it labels the env's
namespace `reliant.dev/obs-disabled: "logs,metadata"`, the node agent drops
those namespaces' logs and customer metadata before export, the operator injects
no OTLP endpoint or token when everything is off, and `/_otel` answers 204
without forwarding. Re-enabling takes effect on the next deploy.

## Rules

- Run `forge env status dev` after `forge env up dev` to verify observability before investigating issues.
- The HyperDX port is declared in `deploy/kcl/dev/main.k` and listed by `forge env up dev` / `forge env status dev`.
- `deploy/observability/otel-collector.yaml` is yours: forge scaffolds it once and never rewrites it. In `deploy/observability/dashboards/` only `*_gen.json` and `*_gen.ndjson` are forge's; everything else there is yours.
- Use the `logevents.go` helpers for structured log events — do not create ad-hoc attribute keys.
- Trace IDs propagate automatically via OpenTelemetry context — no manual instrumentation needed.
