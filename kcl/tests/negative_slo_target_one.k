"""
Negative test — a target of 1 leaves no error budget.
"""

# expect: 1.0 leaves no budget to burn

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
        
        slos = [forge.Slo {name = "a", availability = forge.SloAvailability {}, target = 1.0}]
    }]
})
