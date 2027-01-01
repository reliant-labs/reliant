---
name: observability/destination/exports
description: Send an env's telemetry to more places than `destination` — `Observability.exports = [forge.TelemetryExport {name, kind = "otlp" | "sentry" | "datadog", signals, credential}]` (Honeycomb, Grafana, Sentry, Datadog, PostHog Logs) rendered as extra exporters in the node agent and the local forwarder; credentials by reference; hosted envs deploy only to a control plane that advertises `forwards-telemetry-exports`.
---

# Exports: send telemetry to more places

`destination` is the one backend `forge obs` reads. To ALSO send the same telemetry elsewhere (Honeycomb, Grafana, Sentry, Datadog, PostHog), add `exports`. Only the sending is pluggable: `forge obs` keeps querying the destination, and `destination` is unchanged.

```python
observability = forge.Observability {
    destination = forge.ObservabilityDestination {endpoint = "https://otlp.example.com"}
    exports = [
        forge.TelemetryExport {
            name = "honeycomb", kind = "otlp", endpoint = "https://api.honeycomb.io"
            credential = forge.ObservabilitySecretRef {name = "honeycomb", key = "headers"}   # {"x-honeycomb-team": "<key>"}
        }
        forge.TelemetryExport {
            name = "errors", kind = "sentry", org_slug = "acme"                               # traces + logs
            credential = forge.ObservabilitySecretRef {name = "sentry-export", key = "token"}
        }
        forge.TelemetryExport {
            name = "dd", kind = "datadog", site = "datadoghq.eu"
            credential = forge.ObservabilitySecretRef {name = "datadog-key", key = "api-key"}
        }
    ]
}
```

Each export becomes one exporter in **every collector forge renders for the env** (the node agent on a cluster, the `otel-forwarder` of `forge env up`), added to the pipelines that carry its signals beside the destination. Apps are unchanged.

| `kind` | Exporter (contrib 0.167.0) | `credential` holds | Signals |
|---|---|---|---|
| `otlp` | `otlphttp` (or `otlp` with `protocol = "grpc"`) | JSON object of headers, like `headers_secret`; optional | traces, metrics, logs |
| `sentry` | `sentry` (alpha) | an auth token (`project:read` + `org:read`; `project:write` for `auto_create_projects`); `org_slug` required, `url` defaults to `https://sentry.io` | traces, logs |
| `datadog` | `datadog` | the API key; `site` defaults to `datadoghq.com` | traces, metrics, logs |

- **PostHog** is `kind = "otlp"`: PostHog Logs is OTLP-native, so `endpoint = "https://us.i.posthog.com/i"` (the collector appends `/v1/logs`), `signals = ["logs"]`, `credential` = `{"authorization": "Bearer <project token>"}`. PostHog has no traces or metrics intake, so name `signals` explicitly. Verified from PostHog's docs, not run against a live project.
- **Datadog's OTLP intake** also works as `kind = "otlp"`; use `kind = "datadog"` when you hold an API key and want the exporter's own handling.
- `signals` unset means every signal the kind supports that the env ships. Naming a signal the kind cannot carry (metrics on `sentry`) or the env switched off is refused, never dropped. Profiles are never exported.
- **Secrets are references.** On a cluster the agent reads each credential through a `secretKeyRef` in `agent.namespace`, so the supply rules in Secrets must resolve in `observability/destination` apply to every export (`required_secrets` / `rendered_secrets`). Locally the `key` is the env's secret store (`forge secret set --env dev <key>`); `forge env up` refuses to start without it, and writes the value to a gitignored file under `.forge/logs/.telemetry/exports/` that the forwarder reads. The rendered config never holds a value.
- An export has a bounded in-memory queue of its own: a slow or failing backend loses its own data after a couple of minutes and never holds back the destination. Sentry's exporter cannot retry (one batch can route to several projects) and routes by `service.name`, one Sentry project per service.
- Needs a `destination` (unless every workload and frontend is `forge.OnHosted`, below), a unique `name` per export (it names the exporter and the credential variable), and `enabled = True`.

## Post-deploy verification and rollback

Live backend delivery and authentication are not proven by rendering or collector startup. After applying exports on your cluster or restarting the local forwarder with `forge env up <env>`:

1. Send identifiable telemetry through an instrumented app to the env's collector: use a unique, non-secret marker (for example `export-check-<release>-<nonce>`), record the time and trace ID, and emit a log, a sampled trace and a metric carrying that marker for the signals configured on each export. Keep sending ordinary app traffic during this check.
2. In **each configured backend**, query the correct account/project and time window for that marker: Honeycomb (or another OTLP backend), Sentry's service project, Datadog, and PostHog Logs as applicable. Confirm receipt for every configured signal (PostHog: logs only; Sentry: traces/logs). Check collector logs for authentication/authorization failures, refused data, retries and dropped batches. A healthy collector alone is not proof of authenticated delivery. If data is absent after the backend's ingestion delay, treat the check as failed, not passed.
3. Query the unchanged `destination` for the same supported signals and marker, and confirm fresh ordinary telemetry keeps arriving throughout the check. Record the env/release, backend, signal, marker, receipt time and destination result without credentials.

**Rollback:** if any export fails authentication/delivery or destination delivery degrades, remove the added entries from `Observability.exports` (or set `exports = []` to disable all exports), leaving `destination` unchanged. Re-render and reapply the cluster configuration through the same deployment path and restart the node-agent collector so it loads the updated configuration; locally rerun `forge env up <env>` to reconcile and restart the forwarder. Verify the export pipelines are gone, then send a new marker and confirm fresh telemetry still reaches the destination. Do not disable observability or remove the destination to roll back an export.

## Hosted (`forge.OnHosted`) envs

A hosted workload's telemetry goes to the platform's shared gateway, not to a collector forge renders, so the gateway is what forwards it. The env's exports are recorded in the release shape (`telemetry_exports`, references only) and the env needs no `destination` when every workload and frontend is hosted:

```python
observability = forge.Observability {
    exports = [forge.TelemetryExport {
        name = "honeycomb", kind = "otlp", endpoint = "https://api.honeycomb.io"
        credential = forge.ObservabilitySecretRef {name = "honeycomb", key = "HONEYCOMB_HEADERS"}
    }]
}
```

- `credential.key` names the value in the env's **hosted secret store**: `forge env secret set --env prod HONEYCOMB_HEADERS` (letters, digits and `_`). The release records only that name, never the value; a control plane that forwards exports reads the value from the store. `credential.name` is what a cluster agent reads, if the env also runs one.
- The shape refuses what the shared gateway must not do with your credential: an endpoint (or Sentry `url`) that is not `https`, carries userinfo, is an IP address, or names a host that resolves only inside a network (`localhost`, a single label, `*.local`, `*.internal`, `*.svc`, `*.cluster.local`). `forge env shape` / `forge env deploy` say which.
- **The control plane must forward them.** `forge env deploy` refuses an env with hosted workloads and exports unless the control plane advertises `forwards-telemetry-exports` (from `DeployService/GetCapabilities`), naming the exports and the capability; it never deploys with the exports silently dropped. Reliant Cloud advertises it only while its export path is live (every gateway pod forks into the export tier and that tier is serving), so the refusal can also mean the path is down right now: deploy again later, or put the exports in an env that runs on your own cluster or compose.
- **The credential must hold a readable value, checked before anything is written.** An export whose credential has no value forwards nothing from its first request, and the control plane would accept the deploy anyway. So `forge env deploy` asks the control plane, before the first write, whether each export's `credential.key` holds a live current version at the path the export tier reads, and **refuse** when it does not, naming each export, the secret and the command:
  - `MISSING` (no value, or the env has never been seen: it holds no secrets, and nothing is created to find out): `forge env secret set --env <env> <NAME>` (the value on stdin). `forge env secret set` ensures the env itself, so it works before the first deploy and is never blocked by this check.
  - `DELETED` (the current version is soft-deleted, so the export tier reads nothing): set it again, or undelete it.
  - A refusal says nothing of the deploy was written. An otlp export with no `credential` (no headers) needs no check.
  - `UNKNOWN`, or a check that fails, does **not** refuse: forge warns that the credentials could not be verified ("the deploy proceeds unverified") and goes on. A control plane that forwards exports but does not advertise `reports-telemetry-export-status` cannot judge readability, so forge lists the env's secrets instead and treats a secret with a live current version as present.
- A mixed env (hosted plus cluster, host or compose workloads) still needs a `destination` for the part forge runs: its collectors forward that part, the gateway the hosted part.

### What the platform sends, by kind

The platform's export tier, not the contrib exporters in the table above, sends a hosted env's exports. It dials public addresses only (a name that resolves to a private, loopback, link-local or metadata address is refused at connect time), never follows a redirect, and never sends through a proxy.

| `kind` | Sent as | Differences from a collector you run |
|---|---|---|
| `otlp` | OTLP/HTTP (gzip'd protobuf) to `endpoint` + `/v1/<signal>`, or gRPC with `protocol = "grpc"`; the credential's headers | A header the transport owns (`Host`, `Content-Type`, `Content-Encoding`, ...) in the credential is refused. |
| `sentry` | OTLP/HTTP to each project's ingest host, from its DSN | Routes by `service.name` (a value that is not a Sentry project slug is dropped); a missing project is created only with `auto_create_projects`; a batch for several projects is retried per project, so nothing is sent twice. |
| `datadog` | OTLP/HTTP to `https://otlp.<site>/v1/<signal>` with `dd-api-key` | Metrics are converted to delta (Datadog's OTLP intake drops cumulative counters and histograms while answering 2xx): a counter's first point after a restart is held as its base. APM trace metrics are not computed: the export carries sampled traces. |

- Use `kind = "datadog"` for Datadog metrics on a hosted env: `kind = "otlp"` aimed at Datadog's intake sends your SDK's cumulative counters, which Datadog drops.
- An export receives what the platform stores: after the browser scrub, the GenAI content strip and the env's analytics ceiling, and traces after tail sampling. Profiles and platform data are never exported.
- A slow or failing backend drops its own data (each export has its own queue); it never delays the platform store or another export.
- Exported bytes are metered per env and hour (recorded for the org, not billed yet).
- **Rotation:** set the new value with `forge env secret set`; the platform reads it again within 5 minutes, with no redeploy.
- **Verify** as above (a marker in each backend), from the hosted app's own traffic.

### Is it working? `forge env status <env>`

When the control plane reports it, the Records block of `forge env status <env>` shows how each hosted export is doing over the last day (`--json`: `records.telemetry_exports`); a control plane that does not prints one of the two lines at the end of this section instead. It is read from the control plane's export tier (`DeployService/GetTelemetryExportStatus`, advertised as `reports-telemetry-export-status`, independent of `forwards-telemetry-exports`: status matters most while forwarding is down). It describes and never changes the verdict or the exit code; a read that fails is one line, `could not read telemetry export status: <err>`.

One line per export of the env's current deploy shape: name, kind, signals, the control plane's **state** (upper-cased), items and bytes sent, items dropped, when it last succeeded and last failed (with the failure's class), and the credential name with its state when it is not readable.

| `state` | Means |
|---|---|
| `healthy` | a success inside the window, newer than any failure |
| `failing` | the last failure is newer than the last success, inside the window |
| `idle` | nothing sent or failed inside the window |
| `credential_missing` / `credential_deleted` | the credential holds no readable value: `forge env secret set --env <env> <NAME>` (shown beside it) |
| `not_forwarding` | the export path is not live now: **nothing is being forwarded**, whatever the counts say (they are what was sent before) |

- **Failure classes** (`last_failure_class`, never a response body): `auth` (401/403: wrong or expired credential), `rate_limited` (429), `rejected` (other 4xx), `server` (5xx), `timeout`, `dns`, `connection`, `egress_refused` (the address is not public), `tls`, `credential` (it could not be read or parsed), `config` (the export could not be built), `other`.
- **Drops** by reason: `queue_full`, `failed`, `unavailable`, `shutdown` are lost; `delta_baseline` (datadog's counter baseline) is **held back, not lost** and is shown as such.
- **Credential state** (`credential_state`): `readable`, `missing`, `deleted`, `unknown` (the store could not be asked; `credential_detail` says why), empty when the export declares no credential.
- JSON: `supported`, `forwarding` (`null` when unknown), `window_start`, `detail`, and `exports[]` with `name`, `kind`, `signals`, `credential`, `credential_state`, `credential_detail`, `sent_items`, `sent_bytes`, `dropped[]` (`reason`, `items`), `last_success_at`, `last_failure_at`, `last_failure_class`, `last_reported_at`, `state`. Counts cover `[window_start, now]`.

Two lines say the control plane cannot tell you, and are not a healthy sign:

- `per-export health is not reported by this control plane (it does not advertise reports-telemetry-export-status)`: the env declares exports and the control plane cannot report on them.
- when it also does not advertise `forwards-telemetry-exports`: `the exports are NOT being forwarded`. The deploy was refused for that reason; this is the same fact, seen later (the path can go down after a deploy).

An env that declares no exports prints nothing here.
