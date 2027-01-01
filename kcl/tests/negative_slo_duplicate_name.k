"""
Negative test — two SLOs of one workload share a name.
"""

# expect: an SLO name is unique within the workload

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
        
        slos = [forge.Slo {name = "a", availability = forge.SloAvailability {}, target = 0.99}, forge.Slo {name = "a", latency = forge.SloLatency {threshold = "1s"}, target = 0.99}]
    }]
})
