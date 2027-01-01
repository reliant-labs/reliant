---
name: observability/monitoring-only
description: Monitoring for an app forge did not build and does not deploy — any language, any CI. forge obs init, ingest tokens, the OTEL_* variables per language, the attribute contract forge's own apps follow, what it does not alert on, and an estimate to quote.
applies: any
---

# Monitoring only, any language

For an app forge did **not** build and does **not** deploy: any language, its own CI, its own infrastructure. Nothing in the app changes except three environment variables, and nothing about how it is built or shipped changes at all. Sign-in is required; there is no anonymous path.

**What the team gets:** its traces, logs and metrics in Reliant (dashboards at `https://app.reliantlabs.io/forge/p/<project>/observability/dashboards?env=<env>`); error grouping into issues with new/regressed detection; `forge obs status|logs|traces|issues|issue|metrics|query|changes` for people and agents; and `forge obs check`, a before/after judgement of each new `service.version`, even when no deploy is recorded. It sends no alerts: keep the alerting the team has.

**Honest estimate to quote** (one service, an OTel SDK not yet installed): about 30-60 minutes. Sign in and `forge obs init`: 2 minutes. Add the OTel SDK and auto-instrumentation: 10-30 minutes per language (less when the app already uses OpenTelemetry: then it is only the variables). Store the header as a secret in the deploy system and set the variables: 10 minutes. Verify with `forge obs status <env>`: 5 minutes. Each further service in a known language: about 10 minutes.

## The steps

```bash
forge login                              # a person's sign-in (or RELIANT_TOKEN in CI)
forge obs init prod staging              # registers the envs, mints one ingest token per env, prints the variables
forge obs init --lang python --write     # writes the language's OpenTelemetry bootstrap (below)
forge obs doctor prod                    # after the app has sent anything: which tier each service reached
forge obs status prod
```

`forge project new --in-place --kind observe [--envs staging,prod]` is the scaffold equivalent of the env-document step, with no sign-in and no network: it writes only `deploy/envs/<env>.yaml` per env (default prod), the document below plus a `workloads:` list naming each build unit it finds as deployed by your own pipeline (`runtime: {type: external}`), so `forge release record` works on it unedited (`deploy/record`). `--dry-run` prints them. `obs init` then reads them and writes nothing.

`forge obs init` works in a repo with no forge files, and writes no forge.yaml. It declares each env nothing declares yet in its **env document**, `deploy/envs/<env>.yaml` (below): the project, the env and where its telemetry goes. Commit it: every `forge obs` verb reads the project and the control plane from it. In a directory with no forge files it asks first (`--write-config` writes without asking); `--project <name> --no-write` touches nothing. An env document already there is read, never rewritten, so a re-run only mints a fresh token. An env forge.yaml `envs:` already declares (the legacy shorthand) stays in forge.yaml. A Go repo's name-only forge.yaml that does not load gets `module_path:` from `go.mod`. It refuses an env that `deploy/kcl/<env>/` already declares (`forge env deploy` wires that env's telemetry). `--json` prints a `forge.obs.init/v1` document. The ingest token is printed **once**: store the header in the deploy system's secret store, never in the repo. `forge obs tokens list|create|rotate|revoke` manages the rest of its life: a token per CI system or cluster, `rotate --grace 24h` before expiry (the old one keeps working through the grace), `revoke` for a leaked one (the collector drops it within minutes). Minting, rotating and revoking need the `obs:write` permission (owners and admins hold it).

## The bootstrap file: `forge obs init --lang`

The variables alone get spans in. Issues and release verdicts need three more
things a stock SDK install does not do: `service.version` and
`deployment.environment.name` on every record, and the language's logger bridged
to OTLP logs, so a caught exception becomes an ERROR record carrying
`exception.type`, `exception.message`, `exception.stacktrace`,
`code.function.name` and the active `trace_id`. `forge obs init --lang` prints a
bootstrap file that does all of it for the language you name:

```bash
forge obs init --lang python            # print it (offline: no sign-in, no env registered, no token minted)
forge obs init --lang node --write      # write instrumentation.js into the current directory
forge obs init prod --lang go --write   # register prod, print its variables, and write the Go file
forge obs init prod --write             # the same, the language read from go.mod / package.json / pyproject.toml / Gemfile / *.csproj / pom.xml / build.gradle / Package.swift / *.xcodeproj / deno.json / supabase/functions
```

| `--lang` | Writes | Install | Load it |
|---|---|---|---|
| `python` | `observability.py` | `pip install opentelemetry-sdk opentelemetry-exporter-otlp-proto-http opentelemetry-instrumentation-logging` | call `setup_observability()` once at startup; log with `logger.exception(...)` |
| `node` | `instrumentation.js` (`.cjs` when package.json has `"type": "module"`) | `npm i @opentelemetry/sdk-node @opentelemetry/auto-instrumentations-node @opentelemetry/resources` | `node --require ./instrumentation.js app.js`; log through **pino**: `logger.error({ err }, 'message')` |
| `go` | `internal/observability/observability.go` | `go mod tidy` | `shutdown, err := observability.Setup(ctx)`; log with `observability.LogError(ctx, msg, err)` |
| `ruby` | `observability.rb` (`config/initializers/` in a Rails app) | `gem install opentelemetry-sdk opentelemetry-exporter-otlp opentelemetry-logs-sdk opentelemetry-exporter-otlp-logs opentelemetry-instrumentation-logger` | require it at boot; report a caught exception with `Observability.record_exception(e, 'message')` |
| `dotnet` | `Observability.cs` | `dotnet add package OpenTelemetry` and `OpenTelemetry.Exporter.OpenTelemetryProtocol` | `Observability.CreateLoggerFactory(out var tracing)`; log with `logger.LogError(exception, ...)` |
| `java` (`jvm`; Kotlin and Scala services too) | `otel-java.sh`, executable | `opentelemetry-javaagent.jar`, pinned, next to it (or `OTEL_JAVAAGENT`) | `./otel-java.sh -jar app.jar` instead of `java -jar app.jar`; log with the `Throwable`: `log.error("message", e)` |
| `deno` (`supabase-edge`) | `telemetry.ts` (`supabase/functions/_shared/` beside Supabase functions) | nothing: fetch only | `Deno.serve(serve("/orders/:id", handler))`; log with `logError("message", err, "area.failure")` |
| `swift` (`ios`) | `Telemetry.swift` (a Swift package's only target, else the current directory) | opentelemetry-swift-core + opentelemetry-swift 2.6.0 (Xcode 16.3+: Swift 6.1) | `Telemetry.start()` at launch, `Telemetry.flush()` on backgrounding; log with `AppLog.error("message", error, group: "area.failure")` |
| `android` | `Telemetry.kt` (`app/src/main/java/observability/`) | `io.opentelemetry.android:android-agent` 1.9.0 through `opentelemetry-android-bom:1.9.0-alpha` (compileSdk 37) | `Telemetry.start(this, relay = ..., environment = ...)` in `Application.onCreate`; log with `Telemetry.error("message", e, group = "area.failure")` |

Java's file is a launcher, not code: it starts the JVM under the OpenTelemetry Java agent with `service.version`, `deployment.environment.name`, the `code` semantic-convention opt-in (without it the agent writes `code.namespace` + `code.function`, which issues do not read, instead of `code.function.name`) and SLF4J key-value capture (`error.group`, `event.name`) set. Deno's sends SERVER spans and log records as OTLP/JSON with `fetch`, so it runs on Supabase Edge, where Deno's built-in OpenTelemetry cannot be pointed at your endpoint; use it or `OTEL_DENO=true`, not both. Swift's and Android's are for apps: they send to a relay you run, never to the ingest edge with the token (`observability/instrument`, "Clients"), and take `service.version` from the build (`1.4.0+412`). `--lang kotlin` is refused because it names two runtimes: `android` for an app, `java` for a service.

`--write` never overwrites: a file already there is refused, naming `--force`. A refusal or a bad `--lang` happens before anything is registered, so it never costs a one-time ingest token. The source goes to stdout (redirect it: `forge obs init --lang python > observability.py`); install and load notes go to stderr. `--service` sets the `service.name` the file falls back to when `OTEL_SERVICE_NAME` is unset (default: the directory's name). `--json` adds a `snippet` object (`lang`, `path`, `written`, `install`, `use`, `source`) to the `forge.obs.init/v1` document.

Each server file reads the variables above and nothing else: `service.version` from `SERVICE_VERSION`, else `GIT_SHA`, else `GITHUB_SHA` (set one in CI); `deployment.environment.name` from `DEPLOYMENT_ENVIRONMENT`, else from `OTEL_RESOURCE_ATTRIBUTES` as `obs init` prints it. Each was run against a local OTLP receiver and the records it sent inspected: a logged exception arrives at ERROR with its `exception.*` attributes and a `trace_id` (Swift's on Linux, Deno's under the Deno CLI and Supabase's edge runtime; Android's was compiled into an app, not run on a device). Swift's and Android's read their endpoint and env from the app (Info.plist, BuildConfig) instead of the variables. Limits worth knowing: Node's bridge is pino's (winston and bunyan get `trace_id` in their own output but are not exported, so log through pino or add an OpenTelemetry transport), and Python's handler needs the root logger at a level that passes what you log (the file attaches it; the default `WARNING` already passes `logger.exception`).

## `forge obs doctor`: which tier each service reached

After pointing an app at Reliant, `forge obs doctor <env>` reads what actually arrived (over `--since`, default 1h) and says how far each service got and what is missing:

| Tier | Reached when | What it unlocks |
|---|---|---|
| 0 `traces` | spans arrive with a `service.name` | endpoints, traces, RED metrics |
| 1 `issues` | ERROR log records arrive with `exception.type`, `code.function.name` or `error.group`, and a trace id | the issue inbox (a span's exception event alone does not make an issue) |
| 2 `releases` | every span and log carries `service.version` and a `deployment.environment.name` equal to the env | `forge obs check`, "first seen in" |
| 3 `events` | log records carry `event.name` | named product and business events |

A service's `tier` is the highest one reached with every lower one; `tiers` says each on its own. An env with no ERROR log in the window proves nothing about exception capture, so tier 1 reads as missing (`no_error_logs`), never as passed: provoke a handled error, then read it again. Each gap in `missing[]` has a stable `code` (`no_traces`, `unnamed_service`, `no_logs_exported`, `no_error_logs`, `error_logs_ungroupable`, `error_logs_untraced`, `no_service_version`, `wrong_environment`, `no_events`), the tier it blocks and a `fix`; `suggested[]` carries the commands, typically `forge obs init --lang <language> --write` (the language is what the service reports in `telemetry.sdk.language`) and the re-run. It reads only (two statements over `otel_traces` and `otel_logs`; `--explain` prints them), exits 0 when the telemetry could be read whatever the tiers, and 2 when it could not (`--json`: schema `forge.obs.doctor/v1`). Browser sessions are not services and are not judged.

```bash
forge obs doctor prod --since 15m
forge obs doctor prod --service checkout-api --json
```

## The variables (identical in every language)

| Variable | Value |
|---|---|
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `https://otlp.reliantapi.com` (what `obs init` prints) |
| `OTEL_EXPORTER_OTLP_HEADERS` | `authorization=Bearer <token>`: a secret |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `http/protobuf` |
| `OTEL_SERVICE_NAME` | one per deployable: `checkout-api`, `worker`, `web` |
| `OTEL_RESOURCE_ATTRIBUTES` | `deployment.environment.name=<env>,service.namespace=<project>,service.version=<version>` |

`service.version` is the one value worth wiring with care: set it to what you deploy (a git SHA or release tag, from CI). Release health, the issue inbox's "first seen in" and the version share on every check all key on it. `deployment.environment.name` must equal the forge env name you passed to `obs init`. The organization and environment a span lands in come from the token, never from these attributes, so a mistyped env name mislabels nothing outside its own env.

## Per language (the SDK alone)

`forge obs init --lang <language>` (above) writes what is needed for issues and releases. This table is the bare SDK install, for a language with no snippet or an app that already has its own bootstrap:

| Language | Install | Run |
|---|---|---|
| Node.js | `npm i @opentelemetry/api @opentelemetry/auto-instrumentations-node` | `node --require @opentelemetry/auto-instrumentations-node/register app.js` |
| Python | `pip install opentelemetry-distro opentelemetry-exporter-otlp && opentelemetry-bootstrap -a install` | `opentelemetry-instrument python app.py` |
| Java / Kotlin | download `opentelemetry-javaagent.jar` | `java -javaagent:opentelemetry-javaagent.jar -jar app.jar` |
| .NET | `dotnet add package OpenTelemetry.AutoInstrumentation` | run with the auto-instrumentation launcher script |
| Ruby | `gem install opentelemetry-sdk opentelemetry-exporter-otlp opentelemetry-instrumentation-all` | `OpenTelemetry::SDK.configure { \|c\| c.use_all }` in an initializer |
| Go | `go.opentelemetry.io/otel`, `otlptracehttp`, `otlpmetrichttp`, `otelhttp` / `otelgrpc` | wrap the handlers; or use `forge/pkg/observe`, which reads the same variables |

Every SDK above reads the variables; nothing forge-specific goes in the code. The full recipe per runtime (logs for issues, release stamping, events; Deno, PHP, Swift, Android, React Native, Supabase Edge and Cloudflare Workers too) is `observability/instrument/<runtime>`. The ingest token is a server-side secret: never ship it to a browser or a mobile app.

An LLM or agent app coming from Langfuse, Helicone, OpenLLMetry or OpenInference: the same variables, plus what normalises and what does not yet, in `observability/llm-migration`.

## The contract forge's own apps follow (follow it and every view lights up)

- **Spans:** one SERVER span per inbound request with `http.route` (or `rpc.method`) and the response status; errors set the span status to ERROR and record the exception (`exception.type`, `exception.message`, `exception.stacktrace`).
- **Issues come from log records, not span events:** issues are grouped from log records at ERROR or above, not from a span's exception event: a failure that is only recorded on its span shows in the trace but opens no issue in the hosted inbox (a local `forge obs issues` already groups it; hosted follows once the control plane adopts it). Log each failure once at ERROR or above, inside the request's context, with the same `exception.*` attributes and, where the SDK can stamp it, `code.function.name` (or a pinned `error.group`). Export logs (below). The grouping key and each runtime's recipe: `observability/instrument`; `adopt/monitoring` has the full field list.
- **Logs:** JSON lines with `trace_id` / `span_id` when a span is active (the SDK's log bridge does it), severity in the standard field. Export logs over OTLP (`OTEL_LOGS_EXPORTER=otlp`) when no agent already ships stdout: never both, or every line ships twice.
- **Metrics:** the SDK's HTTP/RPC server duration histograms are enough for the RED dashboards; runtime metrics are a bonus.
- **Never** set attributes under `reliant.*`: the collector deletes them and stamps its own from the token.

## What is different from a forge-deployed app

- `forge obs check` with no deploy recorded judges the newest `service.version` from the first time telemetry showed it: the output says `marker INFERRED`. A canary or a slow rollout moves that moment, so read it as a weaker marker than a recorded deploy.
- `forge env status --signal app`'s runtime checks (`/healthz`, the JSON log shape) are forge-runtime facts; they do not apply.
- **No alerts.** Alert rules, the built-in ones included, come from the declaration `forge env deploy` records (`observability/alerts`). A monitoring-only env has none, so nothing is sent to the org's receivers for it, not even for a new issue. `forge obs issues <env> --status new` lists those.
- `observability: {destination: {endpoint: https://otel.example.com}}` in the env document (or the legacy `monitoring: {endpoint: …}` in forge.yaml, which `obs init` copies into a new env's document) sends to a self-hosted OTLP backend instead: `obs init` prints the variables for it and mints nothing, and the `forge obs` read verbs cannot query it.

## Where it is declared

**Recommended: an env document**, `deploy/envs/<env>.yaml`. It is the same document a KCL env renders to, written by hand and validated against the env schema (`forge project schema env`, apiVersion `forge.dev/env/v1`). The minimal monitoring-only one is five lines:

```yaml
apiVersion: forge.dev/env/v1
project: shop
env: prod
control_plane: {}                                   # Reliant's control plane (endpoint and token env take their defaults)
observability: {destination: {token_from_control_plane: true}}
```

It needs no forge.yaml: the `forge obs` verbs take the project from it. `forge obs init prod` writes it (with `enabled: true` spelled out) when no file declares `prod`; when you wrote it yourself, init registers the env, mints its token and writes nothing. The document grows with the adoption: add `workloads: [{name: api, runtime: {type: external}}]` to record deploys from CI (`deploy/record`). A schema error names the path and the field (`observability.destinaton: unknown field (did you mean "destination"?)`); `forge env validate` checks every document offline, with no forge.yaml and no sign-in, before anything reads it (exit 1 names each bad field; `--json` for CI).

**Legacy shorthand: forge.yaml `envs:` + `monitoring:`.** It keeps working and lowers into the same model; `forge obs init` leaves an env declared there where it is, and never adds one (a new env gets its document). An env is declared in exactly one place: a document, `deploy/kcl/<env>/main.k`, or forge.yaml `envs:`. Any two for one env is a load error naming both; an env that moves to a document or to KCL leaves `envs:`. `forge env validate` checks an `envs:` env too: its name, the `monitoring:` block, and that nothing else declares it. `--project` and `--control-plane` on any `forge obs` verb stand in for forge.yaml in a repo with none.
