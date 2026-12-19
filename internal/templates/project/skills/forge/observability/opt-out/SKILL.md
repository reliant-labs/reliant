---
name: observability/opt-out
description: Turning hosted observability off — all of it (forge.Observability {enabled = False}) or one category (traces, metrics, logs, profiles, customer metadata, browser, edge) with forge.ObservabilitySignals; what each switch stops, session replay as the one opt-in (forge.BrowserTelemetry {replay = True}), the observability_policy the release shape records, and how the platform enforces it at the source. Disabled data is never collected, stored or billed.
---

# Opting out (hosted observability is opt-out)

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
