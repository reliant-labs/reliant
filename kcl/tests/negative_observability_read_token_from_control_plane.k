"""Observability.read is refused beside destination.token_from_control_plane (selfhosted-metrics decision 6)."""

# expect: Observability.read is declared beside destination.token_from_control_plane

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    observability = forge.Observability {
        destination = forge.ObservabilityDestination {endpoint = "https://otlp.example.com", token_from_control_plane = True}
        read = forge.ObservabilityRead {prometheus = forge.PrometheusRead {url = "https://prometheus.example.com"}}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
