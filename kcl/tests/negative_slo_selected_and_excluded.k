"""
Negative test — a procedure both selected and excluded.
"""

# expect: are both selected and excluded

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
        
        slos = [forge.Slo {name = "a", selector = forge.SloSelector {procedures = ["/a.v1.S/*"], exclude_procedures = ["/a.v1.S/*"]}, availability = forge.SloAvailability {}, target = 0.99}]
    }]
})
