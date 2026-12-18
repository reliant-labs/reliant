"""
Negative test — a selector procedure that is not /pkg.Service/Method or /pkg.Service/*.
"""

# expect: are not procedures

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
        
        slos = [forge.Slo {name = "a", selector = forge.SloSelector {procedures = ["shop.v1.CheckoutService"]}, availability = forge.SloAvailability {}, target = 0.99}]
    }]
})
