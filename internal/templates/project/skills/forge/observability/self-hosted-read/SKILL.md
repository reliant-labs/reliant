---
name: observability/self-hosted-read
description: Judge releases of an env deployed to your own cluster from your own Prometheus (Thanos, Mimir, VictoriaMetrics) — `forge.Observability.read`, the token env var, the scrape relabel rule for the version label, `judge_by`, what is and is not evaluated, and running `forge obs check` from CI.
---

# Self-hosted read: `forge obs check` from your own Prometheus

An env forge deploys straight to your cluster keeps its telemetry in your own store. Declare that store as the env's **read source** and `forge obs check` judges each release from it, on your machine or in CI, with your credential. Nothing is sent to Reliant. A hosted env (anything on `forge.OnHosted`, or `destination.token_from_control_plane`) is read through its control plane instead, and declaring `read` on it is a render error.

```kcl
observability = forge.Observability {
    read = forge.ObservabilityRead {
        prometheus = forge.PrometheusRead {
            url = "https://prometheus.internal.example.com"   # https, or http on loopback (a port-forward)
            credential = forge.ReadCredential {token_env = "FORGE_PROMETHEUS_TOKEN"}
            tenant = "team-a"                                  # Mimir/Cortex X-Scope-OrgID
            selector = {cluster = "prod-eu"}                   # narrows every query to this env
            labels = forge.PrometheusLabels {service = "service_name", version = "service_version"}
            judge_by = "version"                               # default; "time" opts into time-only judging
        }
    }
}
```

- **The credential never sits in KCL.** `token_env` names the variable `forge obs check` reads where it runs, and sends as `Authorization: Bearer`. An unset variable is exit 2, naming it.
- **`selector`** is label = value pairs, never PromQL. It must not name the version label.
- **A `control_plane` that keeps only the ledger** (a self-managed env) is fine: telemetry is read from `read`, promotions from the control plane.

## The version label: one relabel rule

The after window is judged at the release's version. A plain scrape does not carry it, so add one rule that copies the pod label forge sets:

```yaml
# Prometheus scrape config (kubernetes_sd_configs: pod)
relabel_configs:
  - source_labels: [__meta_kubernetes_pod_label_app_kubernetes_io_version]
    target_label: service_version
  - source_labels: [__meta_kubernetes_pod_label_app_kubernetes_io_name]
    target_label: service_name
```

With the Prometheus Operator, put the same two rules under a `PodMonitor`'s `podMetricsEndpoints[].relabelings`. With VictoriaMetrics, put them under a `VMPodScrape`'s `podMetricsEndpoints[].relabelConfigs`.

**Without the label** (`judge_by = "version"`, the default), a service's unversioned calls are not judged. The report names it, `version: api: not evaluated (no service_version label on …)`, and its version share is not evaluated. `judge_by = "time"` judges them by the window alone and marks them `time-only`. An old version still serving after a failed rollout is then judged as the release, so this has to be your explicit choice.

## What is judged, and what is not

| Judged from Prometheus | PromQL, per window `[From, To)` at `To` |
|---|---|
| request rate, `error_rate`, `latency` (per service and per endpoint) | `increase(rpc_server_calls_total[w])` / `rpc_server_errors_total` / `histogram_quantile` over `rpc_server_duration_seconds_bucket`. For any other app, `http_server_request_duration_seconds_*` with 5xx as errors |
| version share, `rollout_incomplete` | the release's calls over every version's calls, per service |
| every inference SLI | vLLM's own `vllm:*` metrics |
| `alert_firing` | raw `ALERTS` samples over the baseline and after windows, rebuilt into episodes. Needs the ruler's `prometheus_rule_group_last_evaluation_timestamp_seconds` to cover both windows, or it is not evaluated |
| `workload_restarts` | kube-state-metrics' `kube_pod_container_status_restarts_total` in the env's namespaces. With no such series it is not evaluated, never read as zero restarts |

**Not evaluated** (a Prometheus holds no logs, spans, browser telemetry or scores):

- `new_issue` and `regressed_issue`;
- `changed_op_*`;
- `browser_*`;
- `ai_*`.

Each one is listed in `not_evaluated` with its reason. It **holds the verdict** (INCONCLUSIVE, `reason_code: source_not_evaluated`) only when `release_health.fail_on` names it explicitly, or this call's `--fail-on` does. Gated only by the default `fail_on`, it is listed and holds nothing. KCL cannot tell a `fail_on` written out as the default list from one left at the default, so an env that declares `release_health` with the default `fail_on` beside a `read` is refused until `read.fail_on_explicit` says which it meant: the codes it named (`fail_on_explicit = ["new_issue", "error_rate", …]`), or `[]` when `fail_on` was left at the default. Request counters with no duration histogram leave `latency` not evaluated the same way, never read as zero. The text output says it in one line:

```
source prometheus prometheus.internal.example.com: judged error_rate, latency, alert_firing, workload_restarts, inference_*; not evaluated: new_issue, regressed_issue, …
```

Counts come from `increase`, which extrapolates at the window's edges, so they are estimates. A window shorter than about two scrape intervals holds no samples and reads as no traffic.

## Running it

```bash
export FORGE_PROMETHEUS_TOKEN=…            # a token scoped to read
forge obs check prod --wait --json          # the promotion comes from the env's ledger
forge obs check prod --since 2026-12-15T10:00:00Z --release v1.4.2 --json   # a CI job with no ledger
```

`--since` needs `--release` under the default `judge_by = "version"`: with no release there is no version to narrow the after window to, so the check refuses (exit 1) instead of judging every version's calls. Under `judge_by = "time"` it judges the window alone and marks each service `time_only`.

The client follows no redirect: it stamps your token on every request, so a server that answers a redirect is refused, naming where it pointed. Set `url` to the final address.

A 429 or 503 from the server is asked again after its `Retry-After` (exit 8 when `--wait` runs out). A 401 or 403 is final, exit 2.
