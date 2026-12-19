"""
Positive test — Observability.read declares a Prometheus `forge obs check`
queries directly (selfhosted-metrics.md, slice 2).

  1. a self-managed cluster env renders `observability.read.prometheus` with
     its URL, the env var its token comes from (never a value), its tenant,
     selector, labels and judge_by;
  2. the labels default to the OTel exporter's service_name / service_version
     and judge_by to "version";
  3. fail_on_explicit is the env's release_health.fail_on when it declares
     its own, and empty with no release_health (decision 4); a read's own
     fail_on_explicit names a restated default list explicitly, and [] says
     a release_health left fail_on at the default;
  4. beside a control_plane that keeps only the ledger, read is allowed
     (decision 6);
  5. an env that declares no read renders no `read` key.
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-staging"}
_api = fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}

_full = forge.render(forge.Bundle {
    project = "demo"
    env = "staging"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    observability = forge.Observability {
        read = forge.ObservabilityRead {
            prometheus = forge.PrometheusRead {
                url = "https://prometheus.internal.example.com/prom"
                credential = forge.ReadCredential {token_env = "FORGE_PROMETHEUS_TOKEN"}
                tenant = "team-a"
                selector = {cluster = "prod-eu"}
                labels = forge.PrometheusLabels {service = "job", version = "app_version"}
                judge_by = "time"
            }
        }
    }
    release_health = forge.ReleaseHealth {fail_on = ["error_rate", "inference_ttft"]}
    workloads = [_api]
})

_defaults = forge.render(forge.Bundle {
    project = "demo"
    env = "staging"
    observability = forge.Observability {
        read = forge.ObservabilityRead {prometheus = forge.PrometheusRead {url = "http://localhost:9090"}}
    }
    workloads = [_api]
})

_restated = forge.render(forge.Bundle {
    project = "demo"
    env = "staging"
    observability = forge.Observability {
        read = forge.ObservabilityRead {
            prometheus = forge.PrometheusRead {url = "http://localhost:9090"}
            fail_on_explicit = forge.ReleaseHealth {}.fail_on
        }
    }
    release_health = forge.ReleaseHealth {fail_on = forge.ReleaseHealth {}.fail_on, warn_on = ["browser_page_load"]}
    workloads = [_api]
})

_window_only = forge.render(forge.Bundle {
    project = "demo"
    env = "staging"
    observability = forge.Observability {
        read = forge.ObservabilityRead {
            prometheus = forge.PrometheusRead {url = "http://localhost:9090"}
            fail_on_explicit = []
        }
    }
    release_health = forge.ReleaseHealth {window = "30m"}
    workloads = [_api]
})

_none = forge.render(forge.Bundle {
    project = "demo"
    env = "staging"
    observability = forge.Observability {}
    workloads = [_api]
})

_p = _full.observability.read.prometheus
assert_url = _p.url == "https://prometheus.internal.example.com/prom"
assert_token_env = _p.token_env == "FORGE_PROMETHEUS_TOKEN"
assert_tenant = _p.tenant == "team-a"
assert_selector = _p.selector == {cluster = "prod-eu"}
assert_labels = _p.labels == {service = "job", version = "app_version"}
assert_judge_by = _p.judge_by == "time"
assert_fail_on_explicit = _full.observability.read.fail_on_explicit == ["error_rate", "inference_ttft"]

_d = _defaults.observability.read.prometheus
assert_default_labels = _d.labels == {service = "service_name", version = "service_version"}
assert_default_judge_by = _d.judge_by == "version"
assert_default_no_credential = "token_env" not in _d and "tenant" not in _d and "selector" not in _d
assert_default_fail_on_explicit = _defaults.observability.read.fail_on_explicit == []
assert_restated_fail_on_explicit = _restated.observability.read.fail_on_explicit == sorted([c for c in forge.ReleaseHealth {}.fail_on if c != "browser_page_load"])

assert_window_only_fail_on_explicit = _window_only.observability.read.fail_on_explicit == []
assert_no_read_key = "read" not in _none.observability
