"""A hosted workload does not exempt an explicit node agent from needing a destination."""

# expect: Observability.exports needs a destination

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    observability = forge.Observability {
        node_agents = [forge.NodeAgent {target = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo"}}]
        exports = [forge.TelemetryExport {name = "honeycomb", kind = "otlp", endpoint = "https://api.honeycomb.io"}]
    }
    workloads = [fw.Workload {name = "web", image = "demo", runtime = forge.OnHosted {}}]
})
