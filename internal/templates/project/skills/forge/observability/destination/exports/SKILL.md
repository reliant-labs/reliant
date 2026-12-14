---
name: observability/destination/exports
description: Send an env's telemetry to more places than `destination` — `Observability.exports = [forge.TelemetryExport {name, kind = "otlp" | "sentry" | "datadog", signals, credential}]` (Honeycomb, Grafana, Sentry, Datadog, PostHog Logs) rendered as extra exporters in the node agent and the local forwarder; credentials by reference, hosted envs refused.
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

| `kind` | Exporter (contrib 0.162.0) | `credential` holds | Signals |
|---|---|---|---|
| `otlp` | `otlphttp` (or `otlp` with `protocol = "grpc"`) | JSON object of headers, like `headers_secret`; optional | traces, metrics, logs |
| `sentry` | `sentry` (alpha) | an auth token (`project:read` + `org:read`; `project:write` for `auto_create_projects`); `org_slug` required, `url` defaults to `https://sentry.io` | traces, logs |
| `datadog` | `datadog` | the API key; `site` defaults to `datadoghq.com` | traces, metrics, logs |

- **PostHog** is `kind = "otlp"`: PostHog Logs is OTLP-native, so `endpoint = "https://us.i.posthog.com/i"` (the collector appends `/v1/logs`), `signals = ["logs"]`, `credential` = `{"authorization": "Bearer <project token>"}`. PostHog has no traces or metrics intake, so name `signals` explicitly. Verified from PostHog's docs, not run against a live project.
- **Datadog's OTLP intake** also works as `kind = "otlp"`; use `kind = "datadog"` when you hold an API key and want the exporter's own handling.
- `signals` unset means every signal the kind supports that the env ships. Naming a signal the kind cannot carry (metrics on `sentry`) or the env switched off is refused, never dropped. Profiles are never exported.
- **Secrets are references.** On a cluster the agent reads each credential through a `secretKeyRef` in `agent.namespace`, so the supply rules in Secrets must resolve in `observability/destination` apply to every export (`required_secrets` / `rendered_secrets`). Locally the `key` is the env's secret store (`forge secret set --env dev <key>`); `forge env up` refuses to start without it, and writes the value to a gitignored file under `.forge/logs/.telemetry/exports/` that the forwarder reads. The rendered config never holds a value.
- An export has a bounded in-memory queue of its own: a slow or failing backend loses its own data after a couple of minutes and never holds back the destination. Sentry's exporter cannot retry (one batch can route to several projects) and routes by `service.name`, one Sentry project per service.
- Needs a `destination`, a unique `name` per export (it names the exporter and the credential variable), and `enabled = True`.

## Post-deploy verification and rollback

Live backend delivery and authentication are not proven by rendering or collector startup. After applying exports on your cluster or restarting the local forwarder with `forge env up <env>`:

1. Send identifiable telemetry through an instrumented app to the env's collector: use a unique, non-secret marker (for example `export-check-<release>-<nonce>`), record the time and trace ID, and emit a log, a sampled trace and a metric carrying that marker for the signals configured on each export. Keep sending ordinary app traffic during this check.
2. In **each configured backend**, query the correct account/project and time window for that marker: Honeycomb (or another OTLP backend), Sentry's service project, Datadog, and PostHog Logs as applicable. Confirm receipt for every configured signal (PostHog: logs only; Sentry: traces/logs). Check collector logs for authentication/authorization failures, refused data, retries and dropped batches. A healthy collector alone is not proof of authenticated delivery. If data is absent after the backend's ingestion delay, treat the check as failed, not passed.
3. Query the unchanged `destination` for the same supported signals and marker, and confirm fresh ordinary telemetry keeps arriving throughout the check. Record the env/release, backend, signal, marker, receipt time and destination result without credentials.

**Rollback:** if any export fails authentication/delivery or destination delivery degrades, remove the added entries from `Observability.exports` (or set `exports = []` to disable all exports), leaving `destination` unchanged. Re-render and reapply the cluster configuration through the same deployment path and restart the node-agent collector so it loads the updated configuration; locally rerun `forge env up <env>` to reconcile and restart the forwarder. Verify the export pipelines are gone, then send a new marker and confirm fresh telemetry still reaches the destination. Do not disable observability or remove the destination to roll back an export.

**Hosted (`forge.OnHosted`) envs cannot fan out yet.** Their telemetry goes to the platform's shared gateway, whose build has no `otlp`/`sentry`/`datadog` exporter, so an env with a hosted workload or frontend that declares `exports` is refused at render, naming the exports and the hosted workloads. Put the exports in an env that runs on your own cluster or compose. The gateway's own fan-out is control-plane work, not forge's.
