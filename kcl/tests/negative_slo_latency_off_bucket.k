"""
Negative test — a latency threshold between two histogram bounds would be interpolated, so it is refused.
"""

# expect: must be one of rpc.server.duration's bucket bounds

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {}
    workloads = [fw.Workload {
        name = "api"
        image = "ghcr.io/acme/api"
        runtime = forge.OnCluster {target = _k3d}
        
        slos = [forge.Slo {name = "a", latency = forge.SloLatency {threshold = "300ms"}, target = 0.99}]
    }]
})
