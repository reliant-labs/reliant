"""A hosted workload does not exempt a cluster database from needing a destination."""

# expect: Observability.exports needs a destination

import forge
import forge.workloads as fw

_target = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo"}
output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    databases = [forge.ManagedDatabase {name = "orders", runtime = forge.OnCluster {target = _target}}]
    observability = forge.Observability {
        exports = [forge.TelemetryExport {name = "honeycomb", kind = "otlp", endpoint = "https://api.honeycomb.io"}]
    }
    workloads = [fw.Workload {name = "web", image = "demo", runtime = forge.OnHosted {}}]
})
