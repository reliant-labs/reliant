"""
Negative test — an SLO that sets both an availability and a latency SLI counts two things under one target.
"""

# expect: set exactly one of availability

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
        
        slos = [forge.Slo {name = "a", availability = forge.SloAvailability {}, latency = forge.SloLatency {threshold = "1s"}, target = 0.99}]
    }]
})
