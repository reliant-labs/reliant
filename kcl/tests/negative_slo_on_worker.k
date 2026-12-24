"""
Negative test — a worker serves no rpcs, so it has no SLI.
"""

# expect: slos count the rpcs a service serves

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
        kind = "worker"
        slos = [forge.Slo {name = "a", availability = forge.SloAvailability {}, target = 0.99}]
    }]
})
