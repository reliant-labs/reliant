"""
Negative test — an error-budget selector that is not *, <workload>/* or <workload>/<slo>.
"""

# expect: are not SLO selectors

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {}
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {error_budget = forge.ErrorBudget {slos = ["api"]}}
    workloads = [fw.Workload {
        name = "api"
        image = "ghcr.io/acme/api"
        runtime = forge.OnCluster {target = _k3d}
        
        slos = [forge.Slo {name = "a", availability = forge.SloAvailability {}, target = 0.99}]
    }]
})
