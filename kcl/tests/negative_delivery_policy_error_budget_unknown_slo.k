"""
Negative test — an error budget selecting an SLO the env does not declare would judge nothing.
"""

# expect: which name no enabled SLO of this env

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {}
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {error_budget = forge.ErrorBudget {slos = ["api/availability"]}}
    workloads = [fw.Workload {
        name = "api"
        image = "ghcr.io/acme/api"
        runtime = forge.OnCluster {target = _k3d}
        
        slos = [forge.Slo {name = "a", availability = forge.SloAvailability {}, target = 0.99}]
    }]
})
