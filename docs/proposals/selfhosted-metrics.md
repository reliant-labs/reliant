# Self-hosted metrics: a read path for `forge obs check` without a Reliant control plane

**Status:** accepted. The owner approved the direction on 2026-12-02 (self-hosted
envs get a metrics read path so `forge obs check` can judge metrics, including
the inference SLIs, without a Reliant control plane) and on 2026-12-15 accepted
every recommendation in [section 8](#8-owner-decisions-decided-2026-12-15)
("I build with all 6"), so all six are the
[Settled](#settled-owner-2026-12-15) list and the [rollout](#9-rollout) is
being built, Prometheus first.
**Date:** 2026-12-02; accepted 2026-12-15
**Related:** [start-anywhere.md](start-anywhere.md) (every piece usable on its
own; `forge.yaml` switches lower into `obsbackend.Facts`),
[third-party-telemetry.md](third-party-telemetry.md) (`forge.Telemetry`
scrapes), [mixed-envs.md](mixed-envs.md) (env kinds), forge#3362 (the serving
k3d e2e that found the gap), forge#3371 (the explicit "not evaluated" pattern
this reuses).

## Summary

`forge obs check` today reads exactly two stores: a Reliant control plane, or
the local ClickStack that `forge env up` runs in docker. An env that forge
deploys straight to the user's own cluster (a `self_managed` env, or one with
no control plane at all) resolves to neither, so the check exits 2 before it
reads a single row. The serving e2e hit exactly that: the vLLM scrape is
declared, requests are served, and `obs check staging` exits 2 "not proven".

This proposal adds a **declared read source** per env,
`forge.Observability.read`, that `obs check` queries directly from the
operator's machine or CI:

1. **A Prometheus-compatible endpoint** over the PromQL HTTP API (Prometheus,
   Thanos, Mimir, VictoriaMetrics, and anything else that serves
   `/api/v1/query`). It answers the metric checks: request rate, error rate and
   latency from request metrics, every inference SLI, firing alerts from
   `ALERTS`, and restarts from kube-state-metrics. **Recommended to ship
   first.**
2. **An OTLP-fed ClickHouse the customer runs** (a self-hosted ClickStack, or
   any ClickHouse fed by the OTel collector's `clickhouseexporter`). forge
   already queries that schema with `pkg/obsquery`, so this source answers
   nearly every check the local backend does today. **Second.**

Judging stays client-side with `pkg/releasehealth`, the same rule the control
plane and the local backend apply. A check the source cannot answer is
reported per check as "not evaluated", with the reason, following forge#3371.
Hosted envs do not change: the control plane remains their read path.

"Monitoring requires sign-in" (start-anywhere decision 2) is about Reliant's
hosted observability, and it still holds: there is no claimable or anonymous
path into Reliant's store. This proposal reads the customer's own backend with
the customer's own credential and never contacts Reliant.

## Settled (owner, 2026-12-15)

The owner accepted each recommendation of
[section 8](#8-owner-decisions-decided-2026-12-15) ("I build with all 6"):

1. **Prometheus first.** A Prometheus-compatible source (the PromQL HTTP API)
   ships first; the customer's OTLP-fed ClickHouse follows as slice 6.
2. **Declaration shape:** one optional field on the env's observability block,
   `read = forge.ObservabilityRead {prometheus?, clickhouse?}`, with one strict
   schema per source kind.
3. **The read credential** comes from an env var the declaration names
   (`ReadCredential {token_env}`), resolved on the operator's machine or in CI
   like the control-plane token. A kube Secret read through the operator's kube
   access comes later, with in-cluster sources (slice 4). The env's secrets
   provider is never a source of read credentials.
4. **A check the source cannot answer** holds the verdict (INCONCLUSIVE,
   `source_not_evaluated`) only when the env's `release_health.fail_on` names
   that check explicitly. A check gated only by default is reported not
   evaluated and does not hold the verdict.
5. **Series with no version label** are not judged by default: version-scoped
   checks are reported not evaluated, naming the relabel rule. Judging by time
   window alone is an explicit opt-in on the declaration (`judge_by = "time"`)
   and is labelled "time-only, not version-scoped" in the report.
6. **`read` beside a control plane** is allowed: on a `self_managed` env, `read`
   serves telemetry and the ledger stays on the control plane. `read` combined
   with `destination.token_from_control_plane` is refused at render.

## 1. How `obs check` reads today, and why a directly-deployed env reads nothing

`obsCheck` (`internal/cli/obs_check.go:350`) opens a backend through
`obsCommon.open`. That lowers the env's rendered KCL into `obsbackend.Facts`
(`internal/cli/obs_target.go:68-99`, cached in
`.forge/state/obs-target-<env>.json`) and calls `obsbackend.Resolve`
(`internal/obsbackend/resolve.go:114`). The backend must implement
`obsbackend.HealthReader` (`internal/obsbackend/contract.go:96`); then the
changed-ops, AI and inference passes and attribution run over the report
(`obs_check.go:444-461`).

| Env                                                                  | Backend                        | How it reads                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| -------------------------------------------------------------------- | ------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Hosted (`forge.OnHosted`, or `destination.token_from_control_plane`) | `cloud` (`resolve.go:154-163`) | One `ObservabilityService/GetReleaseHealth` call (`internal/obsbackend/cloud_health.go:22`). The control plane judges with forge's `releasehealth.Judge` against the org's ClickHouse tenant (control-plane `internal/handlers/observability/rpc_get_release_health.go:30-90`, `EXECUTE AS` the org's read user). The AI, changed-ops and inference passes compile `pkg/obsquery` panels and run them through `QueryPanel` and the metrics RPCs (`internal/obsbackend/cloud.go:34-43`, `ops.go:415`, `ai.go:157`). Credential: the env's `control_plane` token, from a flag, an env var, a login or a credential helper (`internal/cli/obs_cloud.go:27-62`).                                                             |
| Local (`forge env up`, host processes or compose)                    | `local`                        | `Local.ReleaseHealth` (`internal/obsbackend/local_health.go:43`) runs `pkg/obsquery` statements with `clickhouse-client` inside the ClickStack (HyperDX + ClickHouse + collector) compose service (`runner.go:85-127`), database `default`, filtered on `deployment.environment.name`. It judges with the env's own `release_health` (`obs_check.go:370-375`) from the instant of the last `forge env up`, or `--since` (`obs_check.go:780-807`). Regressed issues, alerts and restarts are listed as not evaluated (`local_health.go:141`). A container-free env has no store and gets the `noLocalStore` refusal (`resolve.go:193-207`), unless `forge env up` recorded `dev_telemetry=hosted`, which reads the cloud. |
| Directly deployed to the user's cluster                              | none                           | Every path is a refusal, exit 2, before any read (`errors.go:50`).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |

Why the directly-deployed env reads nothing, in the order a user meets it:

1. **Nothing collects its telemetry.** Without a `destination`, cluster
   workloads export nothing: the node agent exists only when a destination is
   declared (`kcl/schema.k:8956-8961`, `kcl/render.k:222-225`). A
   `forge.Telemetry` `MetricsScrape` (the vLLM scrape in the e2e,
   `internal/cli/testdata/ml_serving_e2e/deploy/kcl/serving.k:126-130`) is
   merged into that agent's prometheus receiver, so it is declared and never
   scraped.
2. **With no control plane there is nothing to ask:** "env %s runs on a cluster
   but declares no control_plane or telemetry destination forge can query"
   (`resolve.go:176-178`).
3. **A destination of the user's own is refused for reads:** "telemetry for %s
   goes to %s; forge can query the local ClickStack or the Reliant control plane
   only" (`resolve.go:151-152`). `forge.yaml monitoring.endpoint` says the same
   ("the `forge obs` read verbs cannot query it",
   `internal/config/monitoring.go:57-60`).

The refusal is an error document (exit 2, `suggested[]`), not an INCONCLUSIVE
verdict, so it carries no `reason_code`. The e2e accepts it today
(`internal/cli/ml_serving_k3d_e2e_test.go:587-614`).

## 2. Read sources

### 2.1 Prometheus-compatible (PromQL HTTP API), first

One client covers Prometheus, Thanos Query, Mimir and Cortex (with a tenant
header), VictoriaMetrics (single and `vmselect`), and Grafana's data-source
proxy in front of any of them (verify). forge uses only the read API:
`/api/v1/query` (instant queries), `/api/v1/series` and
`/api/v1/label/__name__/values` (to probe which metric aliases exist), and
`/api/v1/status/buildinfo` (to name the server in the report). Never the admin,
remote-write or rules APIs.

Why first: it is the metrics store a self-hosted cluster most often already
has; vLLM, KServe and kube-state-metrics publish Prometheus metrics natively;
it carries every inference SLI with no loss (the vLLM names, colons and
`_total` included, are stored as exposed, so the alias probe in
`pkg/obsquery/inference.go:13-29` gets simpler, not harder); and it is the
owner's dogfood. The query client exists in a module forge already requires
(`github.com/prometheus/client_golang v1.25.0`, whose `api/prometheus/v1`
package no forge code imports yet), so it adds no dependency.

What it cannot answer: anything that needs spans or logs (new and regressed
issues, changed ops, browser checks, AI tool errors). Those are reported not
evaluated ([section 4](#4-mapping-each-check-to-each-source)).

### 2.2 OTLP-fed ClickHouse the customer runs, second

The tables are the upstream OTel collector `clickhouseexporter` ones
(`otel_traces`, `otel_logs`, `otel_metrics_{gauge,sum,histogram,exponential_histogram,summary}`;
forge's trimmed copy is `internal/obsbackend/obstest/exporter_schema.sql`).
forge does not own that schema, but it already queries it everywhere through
`pkg/obsquery`, and the ClickStack image forge runs locally is the same product
a customer can self-host.

The backend is `obsbackend.Local` with two changes, so it inherits the local
backend's whole check set (RED from spans, new issues from logs, AI, changed
ops, inference) for little code:

- **A `Runner` over ClickHouse's HTTP interface** instead of `docker compose
exec` (`runner.go:70`): `POST /` with the statement in the body and every
  value bound server-side as `param_<name>`, the same binding `DockerRunner`
  uses (`--param_pN=`), plus the `readonly=2` and limit settings it already
  applies. net/http only; no driver dependency.
- **A declared database.** `LocalScope` hard-codes `default` with `Local: true`
  (`resolve.go:213-220`), and `Scope.checkDatabase` refuses `default` on a
  non-local scope (`pkg/obsquery/obsquery.go:213-221`). The self-hosted scope is
  "local" in the sense that matters (no tenant, narrowed by
  `deployment.environment.name`, not `reliant.env.id`) with a declared database
  name (verify that `Local` controls nothing else in `pkg/obsquery`).

On open it probes `system.columns` for the tables and columns forge reads and
refuses, naming the first mismatch, when the customer's exporter version
differs incompatibly. Not evaluated on this source, as locally: regressed
issues (no issue state), and site audits and probes (control-plane features).

### 2.3 The forge dev stack's ClickStack, for a k3d env (optional)

A k3d env whose agent exports to this machine's ClickStack
(`destination.endpoint = "http://host.k3d.internal:4318"`) could resolve to the
existing local backend with no new code beyond a `Resolve` row. It helps the
inner loop on k3d and nothing else: it exists only on the developer's machine,
never in CI or production. It is listed for completeness and is not in the
rollout; [2.2](#22-otlp-fed-clickhouse-the-customer-runs-second) covers the
same need durably.

## 3. Declaration in KCL

A new optional field on `forge.Observability` (`kcl/schema.k:8932`), the env's
existing observability block:

```kcl
observability = forge.Observability {
    read = forge.ObservabilityRead {
        prometheus = forge.PrometheusRead {
            # One of url or service.
            service = forge.ClusterServiceRef {namespace = "monitoring", name = "prometheus-operated", port = 9090}
            # url = "https://prometheus.internal.example.com"
            credential = forge.ReadCredential {token_env = "FORGE_PROMETHEUS_TOKEN"}
            tenant = "team-a"                          # Mimir/Cortex X-Scope-OrgID; not a secret
            selector = {cluster = "prod-eu"}           # extra label matchers on every query
            labels = forge.PrometheusLabels {           # defaults shown
                service = "service_name"
                version = "service_version"
            }
        }
        # Slice 6:
        # clickhouse = forge.ClickHouseRead {url = "https://ch.example.com:8443", database = "otel",
        #     credential = forge.ReadCredential {user_env = "CH_USER", password_env = "CH_PASSWORD"}}
    }
}
```

Rules, checked at render (each a KCL `check` with a message that names the
fix):

- `read` is refused on an env where anything is bound to `forge.OnHosted`, or
  whose `destination.token_from_control_plane` is set: that telemetry is in the
  control plane, and two read paths for one env would give two answers
  ([section 6](#6-hosted-envs-no-change)).
- `prometheus` takes exactly one of `url` or `service`. `url` must be `https://`
  unless its host is loopback (an operator's own `kubectl port-forward`).
- `selector` and `labels` are maps of Prometheus label names (validated against
  `^[a-zA-Z_][a-zA-Z0-9_]*$`) to plain values, never raw PromQL.
- **No secret value is ever in KCL.** `credential` names where the operator's
  credential comes from (decision 3).

**Lowering.** `obsTargetFromEntities` adds a `Read` fact to `obsbackend.Facts`
(kind, URL or service, label map, credential names; never a value), and
`Resolve` gains rows ahead of today's refusals:

| Facts                                                        | Today                            | Proposed                                                                 |
| ------------------------------------------------------------ | -------------------------------- | ------------------------------------------------------------------------ |
| `read` declared, nothing hosted                              | refused or `cloud` by other rows | `prometheus` or `clickhouse`, reason "observability.read: <kind> <host>" |
| `read` declared and a `control_plane` (a `self_managed` env) | `cloud`                          | the read source for telemetry; the ledger stays on the control plane     |
| `read` declared with `--backend local` or `--backend cloud`  | —                                | the flag wins, as now; `--backend prometheus\|clickhouse` is added       |
| hosted                                                       | `cloud`                          | unchanged (`read` cannot be declared)                                    |

**forge.yaml.** Following start-anywhere decision 8 (YAML holds switches and
simple values, KCL holds topology, both lower into `obsbackend.Facts`), a repo
with no `deploy/kcl` gets `monitoring.read.prometheus: {url, token_env,
tenant}` in a later slice. The same env declaring `read` in both is a load
error, as for every shared fact.

**The subject and its windows.** The new backends judge, as the local one does,
with the env's recorded `release_health` policy. The promotion instant and
version come from the env's ledger (`selectLedger`,
`internal/cli/binding_store.go:359`): this machine's file ledger
(`internal/ledgerfile`) for an env with no control plane, or the control
plane's for a `self_managed` env. `--release`, `--promotion` and `--since`
pick the subject as they do today. A CI job on a machine that did not deploy
and whose env keeps a file ledger has no promotion to read, so it passes
`--since` or `--release` with `--since` (the error says so); this is the file
ledger's documented limit ("a team's answer is a control plane",
`internal/ledgerfile/doc.go`), not a new one. Promotion gates (`LiveAt`) are
read from the same ledger where it holds them.

## 4. Mapping each check to each source

**Windows.** `releasehealth.Plan` gives fixed before and after ranges. For
counter and histogram checks, each is one instant query at `time = To` with a
range of `To - From`: `increase(x[<To-From>s])`. Alert state instead needs range
sampling and transition reconstruction across both windows (see below), never
just an instant selector at each window's end. Two consequences for counters,
both stated in the report:
`increase` extrapolates at the window edges, so counts compared with
`min_requests` or `error_rate_min_errors` are estimates (forge compares the
rounded value); and a window shorter than about two scrape intervals has no
samples, which reads as no traffic, not as healthy.

**Version scoping.** Today's after window is scoped to the release by the OTel
resource attribute `service.version`, which forge sets from the pod label
`app.kubernetes.io/version`. A plain Prometheus scrape does not carry it; the
scrape needs one relabel rule
(`__meta_kubernetes_pod_label_app_kubernetes_io_version` → `service_version`),
which the `observability/self-hosted-read` skill gives for raw config,
`PodMonitor` and VictoriaMetrics' `VMPodScrape`. Without the label (probed once
per check), what happens is decision 5.

**Request metrics.** For a forge-built Go service the RED source is the
interceptor's `rpc.server.calls`, `rpc.server.errors` and `rpc.server.duration`
(`pkg/observe/interceptors.go:270-291`), exposed on `/metrics` as
`rpc_server_calls_total`, `rpc_server_errors_total` and
`rpc_server_duration_seconds_bucket` (verify the exporter's unit suffixing).
For other apps the default is OTel semconv `http.server.request.duration`
(`http_server_request_duration_seconds_bucket`, status from
`http_response_status_code`). Both are overridable on `PrometheusRead`
(`requests = forge.PrometheusRequestMetric {...}`), because a non-forge app
names its metrics as it likes.

`$w` is the window's length. `$scope` retains the declared environment and
service selectors but has no target-version matcher (including in the declared
`selector`); `$sel` adds the window's version matcher to `$scope`. Version share
must use `$scope`, not `$sel`: for each service, divide the target version's
increase in calls by the sum of calls across **all** versions in that scope.
A zero denominator is no traffic, not 100% share; traffic without a version label
cannot establish rollout completeness and follows decision 5.

| Check                                                              | Prometheus                                                                                                                                                                                       | Self-hosted ClickHouse                                                                          | Notes                                                                                                                                                                        |
| ------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Request rate (`min_requests`, `low_traffic`)                       | `sum by (service_name) (increase(rpc_server_calls_total{$sel}[$w]))`                                                                                                                             | As local: server spans (`obsquery.Overview.RED`)                                                | Estimated count (see Windows).                                                                                                                                               |
| `error_rate`                                                       | `sum by (service_name) (increase(rpc_server_errors_total{$sel}[$w]))` over the calls; for HTTP, `http_response_status_code=~"5.."` over all                                                      | As local                                                                                        | Per endpoint by `procedure` / `http_route` where the label exists; else service-level, as the local backend falls back (`local_health.go:76-80`).                            |
| `latency` (p95 ratio)                                              | `histogram_quantile(0.95, sum by (le, service_name) (increase(rpc_server_duration_seconds_bucket{$sel}[$w])))`                                                                                   | As local (`quantilesExactWeighted` of span duration)                                            | Bucket-interpolated, like the hosted ingress histogram; the local span path is exact. Native histograms take the same expression (verify).                                   |
| Version share, `rollout_incomplete`, `window_not_live`             | `sum by (service_name, service_version) (increase(<calls>{$scope}[$w]))`; target / all versions per service                                                                                      | As local                                                                                        | Needs the version label.                                                                                                                                                     |
| `inference_ttft`, `inference_itl`, `inference_e2e_latency`         | `histogram_quantile(0.95, sum by (le, service_name) (increase(vllm:time_to_first_token_seconds_bucket{$sel}[$w])))`; ITL and e2e the same, over the aliases in `pkg/obsquery/inference.go:61-68` | As local (the existing panels)                                                                  | Requests: `increase(vllm:e2e_request_latency_seconds_count[$w])`, floor `inference_min_requests` in both windows.                                                            |
| `inference_error_rate`                                             | `increase(vllm:request_success_total{finished_reason="error",$sel}[$w])` over `increase(vllm:request_success_total{$sel}[$w])`                                                                   | As local                                                                                        |                                                                                                                                                                              |
| `inference_throughput`                                             | `increase(vllm:generation_tokens_total[$w])` over `increase(vllm:e2e_request_latency_seconds_sum[$w])`                                                                                           | As local                                                                                        | Same derivation as `obs_check_inference.go:150-180`: tokens per second of request time.                                                                                      |
| `inference_kv_cache`                                               | `sum(sum_over_time(vllm:kv_cache_usage_perc{$sel}[$w])) / sum(count_over_time(vllm:kv_cache_usage_perc{$sel}[$w]))`                                                                              | As local (`InferenceKVCacheAveragePanel`)                                                       | Sample-weighted across pods, matching the ClickHouse read; never `avg(avg_over_time)`, which weights each pod equally.                                                       |
| `alert_firing`                                                     | Range samples of `ALERTS{alertstate="firing",$scope}` across both windows; reconstruct opened / already-firing / flapping transitions (below)                                                    | Not evaluated (no alert state)                                                                  | Only rules that this Prometheus or its ruler evaluates; Alertmanager silences are not seen. `severity="critical"` is the critical convention (verify against Mimir's ruler). |
| `workload_restarts`                                                | `increase(kube_pod_container_status_restarts_total{namespace="<env ns>"}[$w])`, reason from `kube_pod_container_status_last_terminated_reason`                                                   | Not evaluated, unless the customer's collector writes `k8s.container.restarts` (then as hosted) | Needs kube-state-metrics in that Prometheus; absent series is "not evaluated", never zero restarts.                                                                          |
| `new_issue`                                                        | Not evaluated: no logs                                                                                                                                                                           | As local (`localNewIssuesSQL`)                                                                  |                                                                                                                                                                              |
| `regressed_issue`                                                  | Not evaluated                                                                                                                                                                                    | Not evaluated (no issue state), as local today                                                  |                                                                                                                                                                              |
| `changed_op_errors`, `changed_op_latency`                          | Not evaluated: needs span code attributes                                                                                                                                                        | As local (`obsbackend.Local.Ops`)                                                               |                                                                                                                                                                              |
| `ai_error_rate`, `ai_latency`                                      | Not evaluated in slice 3. Later: `gen_ai_client_operation_duration_seconds` (count, p95, `error_type`)                                                                                           | As local (`obsbackend.Local.AI`)                                                                | The semconv GenAI metric exists only where the client SDK emits it (verify per SDK).                                                                                         |
| `ai_tool_errors`                                                   | Not evaluated: spans only                                                                                                                                                                        | As local                                                                                        |                                                                                                                                                                              |
| `browser_*`                                                        | Not evaluated: RUM spans                                                                                                                                                                         | As local, if the customer's collector receives browser OTLP                                     | Static-site edge traffic and site audits exist only on Reliant hosting.                                                                                                      |
| `probe_failed`, `probe_latency`, `seo_regressed`, `a11y_regressed` | Not applicable: control-plane features                                                                                                                                                           | Not applicable                                                                                  |                                                                                                                                                                              |

**Alert history.** Read range samples of `ALERTS` for the full baseline and
`[P, after.To)`, plus one rule-evaluation interval before the baseline to
establish its starting state. Preserve source timestamps and rule evaluations:
use raw range vectors (chunked if necessary), not coarse end-point samples that
can skip a short-lived firing episode. If using `query_range`, its step must be
no larger than the rule-evaluation interval and it must preserve evidence of
every firing evaluation; lookback-carried samples alone cannot establish a
transition time. Group by stable alert labels (excluding `alertstate` and the
release version), retain severity, and reconstruct firing starts, continuations,
resolutions and re-openings. Firing before P and still firing at P is already
firing; a baseline episode that resolves and re-opens is flapping. Apply the
alert-baseline rule to those episodes. Any new episode starting in
`[P, after.To)` is opened even if it resolves before `after.To`.

Absence of an `ALERTS` series means inactive only when rule-evaluation history
confirms coverage at that time. Probe retention and ruler/evaluation continuity
for both windows; missing baseline, scrape/evaluation gaps, unknown cadence or
insufficient retention makes `alert_firing` not evaluated with a fixed missing-
history reason, never an empty healthy history or a guessed opened/baseline
classification. Carry that limitation into the inconclusive handling below.

**Required query fixtures (slice 3).** Both the recorded-response tests and the
real-engine fixture must cover these cases:

| Fixture                                                                                                            | Expected evidence                                                                                     |
| ------------------------------------------------------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------- |
| After `[P, P+10m)`: inactive at P, firing at P+2m, resolved at P+3m, inactive at P+10m; complete baseline inactive | An opened alert, not a pass from an empty end selector.                                               |
| Baseline: firing, resolved, firing again before P, still firing at P                                               | Reconstructed baseline flapping / already-firing evidence, not a newly opened alert.                  |
| Baseline samples unavailable or evaluation coverage has a gap                                                      | `alert_firing` not evaluated for missing history, never healthy.                                      |
| Same service/env: old version 60 calls, target version 40 calls in the after window; other env traffic excluded    | Target share 40 / (60 + 40) = 40%; `rollout_incomplete` when policy requires more than 40%, not 100%. |

**Reporting "not evaluated", per check.** forge#3371 established the shape:
one `not_evaluated` entry per check that could not be judged, prefixed and
carrying a fixed reason phrase, never backend text
(`inference: inference_kv_cache: not evaluated (the read timed out)`,
`pkg/releasehealth/inference.go:359-372`; `kvCacheUnreadReason`,
`internal/cli/obs_check_inference.go:109-135`). This proposal adds a source
reason to the same list and the same field:

```
new_issue: not evaluated (the prometheus source holds no logs)
changed_op_errors: not evaluated (the prometheus source holds no spans)
workload_restarts: not evaluated (no kube_pod_container_status_restarts_total in the prometheus source)
inference: opt: inference_ttft: not evaluated (no service_version label on vllm:time_to_first_token_seconds)
```

One function, `releasehealth.WithSourceCapabilities(report, caps)`, writes
them from the source's declared capability set, so the reasons are uniform and
the CLI's text output can say in one line what was judged and what was not:
`PASS (prometheus at prometheus-operated.monitoring:9090: judged error_rate,
latency, inference_*; not evaluated: new_issue, regressed_issue,
changed_op_* — no logs or spans)`. Whether such an entry holds the verdict is
decision 4.

**Document changes, all additive.** `scope.backend` gains the values
`prometheus` and `clickhouse`; `scope.source` (new) names the kind and the host,
never a credential or a path with userinfo; `services[].signal` gains
`metrics`; a new `reason_code`, `source_not_evaluated`, joins the
INCONCLUSIVE codes ahead of `no_request_telemetry` in `InconclusiveCode`
(`pkg/releasehealth/releasehealth.go:1463`); the `--gate-json` document's
details carry the source kind beside the backend (`obs_check.go:984`). A
structured per-check list beside `not_evaluated` (code, status, reason,
source) was considered and left out: `not_evaluated` is `[]string` and stays
so in v1, and no consumer branches per check yet.

## 5. Security and network

**Where it runs.** `obs check` runs on the operator's machine or in CI, never
on Reliant. The only network traffic is to the declared source (and to a
control plane only if the env keeps its ledger there).

**Reaching the source.**

- **`url`:** reachable from wherever the check runs: a CI runner inside the
  network, a VPN, or a public endpoint behind auth. `https://` is required
  unless the host is loopback, which covers an operator's own `kubectl
port-forward`.
- **`service`:** an in-cluster Service reached through the Kubernetes API
  (`pods/portforward`), with no listener, NodePort or ingress, using the
  kubeconfig context forge already uses for the env's cluster.
  `pkg/dbquery/kubedial` does exactly this for Postgres (EndpointSlices to a
  ready pod, a SPDY-over-websocket stream per connection,
  `pkg/dbquery/kubedial/kubedial.go:1-30`); its dialer is generalised into an
  `http.Transport.DialContext` (verify that nothing in the dialer is
  CloudNativePG-specific beyond `ServiceName`). The kube API is the access
  boundary: the operator needs `get endpointslices` and `create
pods/portforward` in the source's namespace, and nothing in the cluster is
  exposed.

**Credentials.** Never in KCL, the rendered env, `forge env render`, the
`obs-target` cache, `--explain`, the JSON document or a gate document. The
credential is the operator's read credential, not a workload secret, so it is
resolved the way the control-plane token already is (a flag or an env var named
in the declaration, `obs_cloud.go:14-33`), with a kube Secret read through the
operator's own kube access as the in-cluster option (decision 3). Error
messages name the URL host and the env var, never the value; a URL with
userinfo is refused at render.

**Read-only by construction.** Prometheus: only the query, series, label and
buildinfo endpoints. ClickHouse: only `SELECT`s compiled by `pkg/obsquery`, each
with `readonly=2` (`runner.go:44-66`); the skill recommends a read-only
ClickHouse user and a Prometheus token scoped to read.

**Query construction.** PromQL has no bind parameters, so values never reach a
query as text: service names, versions and namespaces are quoted as PromQL
string literals by one escaping function with a fuzz test; metric and label
names are validated against the Prometheus name grammar; the `selector` is
built from validated pairs. ClickHouse keeps server-side parameters.

**Bounds.** Each check issues a fixed, small set of queries (about two per
signal per window), each with a timeout and a series cap (Prometheus' `limit`
parameter where the server supports it, else a client-side cap; verify the
minimum version). A result over the cap is "not evaluated (too many series)",
never a truncated judgement. A 429 or 503 maps to today's retry path (exit 8,
`obs_check_retry.go:45`).

## 6. Hosted envs: no change

An env with anything on `forge.OnHosted`, or whose telemetry goes to the
control plane (`destination.token_from_control_plane`), resolves to `cloud`
exactly as today, and declaring `read` on it is a render error. The control
plane remains the read path; `GetReleaseHealth`, `QueryPanel` and the metrics
RPCs are unchanged, and no proto, migration or control-plane change is part of
this proposal. Hosted dev telemetry (`dev_telemetry=hosted`) is unchanged.

A `self_managed` env (a control plane keeps its ledger, nothing is hosted,
`pkg/release/env.go:22-28`) may declare `read`: its telemetry reads go to the
source and its ledger reads to the control plane. What the control plane would
show for that env's observability is out of scope; with `read` declared it
holds none of that env's telemetry.

## 7. Alternatives considered

| Alternative                                                                            | Why not                                                                                                                                                                                                                                                                                                                                                                           |
| -------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Compile `pkg/obsquery` panels to PromQL generically                                    | Would make `forge obs metrics query` work against Prometheus too, but the panel model is ClickHouse-shaped (OTel attribute names, exact quantiles, `lagInFrame` deltas), and a generic translator would hide semantic differences. Typed readers per check family are smaller and testable against recorded responses. A passthrough `obs metrics query --promql` can come later. |
| Deploy a forge-managed ClickStack into every self-hosted env                           | Makes forge operate a database the customer did not ask for, beside the Prometheus they already run. A declared `forge.Observability` store may be offered later; the read path is needed either way.                                                                                                                                                                             |
| Have the Reliant control plane query the customer's Prometheus                         | Contradicts "without a Reliant control plane", needs network reachability from Reliant into the customer's network, and puts the customer's credential at Reliant.                                                                                                                                                                                                                |
| Export to Reliant for judging (OTLP or remote write)                                   | That is hosted monitoring (start-anywhere step 1), sign-in required, and it already exists for those who want it. It does not serve a customer who keeps telemetry in-house.                                                                                                                                                                                                      |
| Federate the customer's Prometheus into a local ClickStack and use the local backend   | Needs docker wherever the check runs, copies data, and is slower and less exact than querying the source.                                                                                                                                                                                                                                                                         |
| Extend `observability.destination` to mean "also read from here"                       | A destination is an OTLP write endpoint; the read API is a different URL and protocol (Prometheus never accepts OTLP at its query endpoint), with a different credential. One field for both would be wrong for every Prometheus.                                                                                                                                                 |
| Treat every check the source cannot answer as informational, as the local backend does | Simple, but a release could PASS a gate the author explicitly asked for without it being judged. Kept as option (c) of decision 4.                                                                                                                                                                                                                                                |

## 8. Owner decisions (decided 2026-12-15)

| #   | Decision                                | Options                                                                                                                                                                                                                                                                                                                                 | Recommendation                                                                                                                                                                                                                                                                                                        | Blocks                                                |
| --- | --------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------- |
| 1   | Which source ships first                | (a) Prometheus-compatible; (b) customer ClickHouse; (c) both in one release.                                                                                                                                                                                                                                                            | (a). It is what self-hosted clusters run, it carries every inference SLI losslessly, and it is the dogfood. (b) is cheaper per check (it reuses `obsbackend.Local`) and follows as slice 6.                                                                                                                           | Slice order; the e2e dogfood.                         |
| 2   | Declaration shape                       | (a) `Observability.read = forge.ObservabilityRead {prometheus?, clickhouse?}`; (b) one `Observability.metrics_source` field taking either kind; (c) a separate top-level entity.                                                                                                                                                        | (a). A ClickHouse source is not only metrics (it holds spans and logs), so "metrics_source" would misname it; per-kind fields keep each schema strict and leave room for an Alertmanager source. When both are declared, metric checks read Prometheus and span and log checks read ClickHouse.                       | Slice 2 (schema), the skill.                          |
| 3   | Where the read credential comes from    | (a) the operator's credential, from an env var the declaration names (`token_env`), like the control-plane token; (b) also a kube Secret read through the operator's kube access, for in-cluster sources; (c) the env's secrets provider (`FileSecrets`, `ExternalSecrets`, `GCPSecretManager`).                                        | (a) in slice 2, (b) with slice 4, not (c). A `self_managed` env's secrets are write-only by design ("must never be pullable", `pkg/release/env.go:22-28`), and a read credential is the operator's, not the workload's. This narrows "from the env's secrets provider" in the brief, so it needs your call.           | Slices 2 and 4.                                       |
| 4   | A gated check the source cannot answer  | (a) it holds the verdict (INCONCLUSIVE, `source_not_evaluated`) only when the env's `release_health.fail_on` names it explicitly; one gated by default is reported not evaluated and does not hold; (b) it always holds; (c) it never holds (the local backend's precedent for `regressed_issue`, `alert_firing`, `workload_restarts`). | (a), the forge#3371 rule (an inference entry holds only when `fail_on` gates it). (b) would mean a Prometheus-only env never passes with the default `fail_on` (`new_issue`, `regressed_issue` need logs). Telling an explicit `fail_on` from the default after KCL fills it in needs a marker in the shape (verify). | `WithSourceCapabilities`, verdict semantics, slice 1. |
| 5   | Prometheus series with no version label | (a) version-scoped checks are not evaluated, naming the relabel rule; (b) judged by time window alone, labelled "time-only, not version-scoped"; (c) (a) by default, (b) when the declaration opts in (`judge_by = "time"`).                                                                                                            | (c). Time-only judging can pass an old version still serving after a failed rollout, so it must be the author's explicit choice, never a silent fallback.                                                                                                                                                             | The Prometheus mapping (slice 3).                     |
| 6   | `read` beside a control plane           | (a) on a `self_managed` env, `read` wins for telemetry and the ledger stays on the control plane, and `read` with `token_from_control_plane` is refused; (b) refuse `read` on any env with a `control_plane`; (c) the control plane wins.                                                                                               | (a). A team can keep its ledger and approvals on a control plane while its telemetry stays in-house; the one combination that gives two answers (telemetry sent to the control plane and read elsewhere) is refused.                                                                                                  | `Resolve` rows (slice 2).                             |

## 9. Rollout

Each slice ships alone, behind nothing, because each is additive: a new
optional KCL field, new `scope.backend` values, new `not_evaluated` phrases and
a new `reason_code`. Old CLIs never meet the field (it is in the env's KCL, not
in the release shape), and hosted envs are untouched.

1. **Refactor, no behaviour change.** Move the inference read out of
   `internal/cli/obs_check_inference.go` into an `obsbackend.InferenceReader`
   implemented by `Local` and `Cloud` with today's panels, so a third backend
   implements a typed read rather than ClickHouse panels. Add
   `releasehealth.WithSourceCapabilities` (decision 4) with the local backend's
   existing not-evaluated set as its first caller.
2. **Declaration.** `forge.ObservabilityRead`, `forge.PrometheusRead` (`url`
   only), `forge.ReadCredential {token_env}`, the render checks of
   [section 3](#3-declaration-in-kcl), `Facts.Read`, the `Resolve` rows and
   `--backend prometheus`. `forge env render` shows the declaration without
   secrets.
3. **Prometheus backend.** `obsbackend.Prometheus` over
   `client_golang/api/prometheus/v1`: the alias and label probes, the PromQL
   builder with its escaping and fuzz test, `HealthReader` (request RED, version
   share, `ALERTS`, kube-state-metrics restarts, judged by
   `releasehealth.Evaluate` with the env's policy) and `InferenceReader`. Tests:
   `-short` unit tests against recorded API responses through `httptest`;
   a slow test against a real Prometheus fed a fixture through its TSDB
   backfill (`promtool tsdb create-blocks-from openmetrics`, verify), so the
   expressions are proven against the engine, not a fake.
4. **In-cluster sources.** `PrometheusRead.service` through the generalised
   `kubedial` transport, and `ReadCredential {secret}` read through the kube
   API (decision 3b).
5. **k3d dogfood: the serving e2e judges the inference SLIs.** In
   `internal/cli/testdata/ml_serving_e2e/`, a Prometheus (image pinned by
   digest and imported into k3d like the vLLM image,
   `ml_serving_k3d_e2e_test.go:115-116`) as a `forge.Manifests` in the staging
   env, scraping the predictor's port 8080 by pod service discovery
   (`serving.kserve.io/inferenceservice=opt`) every 5s with the
   `app.kubernetes.io/version` → `service_version` relabel, and the staging env
   declaring `read.prometheus.service` at it. The test then sends at least 50
   completions before and 50 after a v1 → v2 promotion
   (`inference_min_requests` applies to both windows), runs
   `forge obs check staging --json` with a short `--window`, and asserts that
   `inference[]` is present and that TTFT, ITL, e2e latency, error rate,
   throughput and KV cache were each judged, replacing today's "exit 2 is
   accepted" (`:587-614`). A second call with
   `--threshold inference_min_requests=100000` and `fail_on` naming an inference
   finding asserts INCONCLUSIVE `inference_not_evaluated`, so the negative path
   is proven too. Under the existing `e2e && ml_serving_e2e` tags; it adds
   about one window plus a Prometheus image pull to the run (verify the window
   minimum the check accepts).
6. **Customer ClickHouse.** `forge.ClickHouseRead`, the HTTP `Runner`, the
   declared database scope, the schema probe, and an integration test against
   the pinned ClickStack image forge already runs locally.
7. **Start anywhere.** `forge.yaml monitoring.read` for repos without
   `deploy/kcl`; the `observability/self-hosted-read` skill (scrape and relabel
   recipes for raw Prometheus, Prometheus Operator and VictoriaMetrics; Mimir's
   tenant; CI recipes); a `scope: any` benefit entry, checked in a scratch repo
   before it lands.

**Later, not in this proposal:** an Alertmanager API source for alert state and
silences; the GenAI semconv metrics for `ai_error_rate` and `ai_latency` from
Prometheus; `forge obs metrics query --promql`; SigV4 (Amazon Managed
Prometheus) and Google auth (Managed Service for Prometheus) beyond a bearer
token (verify what each needs); the dev-stack row of
[2.3](#23-the-forge-dev-stacks-clickstack-for-a-k3d-env-optional).

**Recovery.** Every slice rolls forward. A wrong PromQL mapping is a patch to
the builder; the declaration is optional, so an env that removes `read` is back
to today's behaviour in one edit.
