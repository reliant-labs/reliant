"""A read beside release_health's default fail_on, with no fail_on_explicit,
is refused: KCL cannot tell the default list written out from the default,
and only a named check the read source cannot answer holds the verdict."""

# expect: release_health.fail_on is the default list and Observability.read is declared

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-staging"}

output = forge.render(forge.Bundle {
    project = "demo"
    env = "staging"
    observability = forge.Observability {
        read = forge.ObservabilityRead {prometheus = forge.PrometheusRead {url = "http://localhost:9090"}}
    }
    release_health = forge.ReleaseHealth {fail_on = ["new_issue", "regressed_issue", "error_rate", "alert_firing", "probe_failed", "browser_errors", "browser_failed_requests", "browser_page_load"]}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
