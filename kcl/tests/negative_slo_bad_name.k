"""
Negative test — an SLO name must be lowercase letters, digits and - (it becomes part of an alert name).
"""

# expect: Slo.name 'Checkout_Avail'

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
        
        slos = [forge.Slo {name = "Checkout_Avail", availability = forge.SloAvailability {}, target = 0.99}]
    }]
})
