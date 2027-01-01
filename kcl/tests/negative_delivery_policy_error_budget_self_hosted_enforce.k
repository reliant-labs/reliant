"""
Negative test — an enforcing error budget on an env with no control plane: nothing computes the budget there.
"""

# expect: error_budget is "enforce", but this env has no control_plane

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {}
    delivery_policy = forge.DeliveryPolicy {error_budget = forge.ErrorBudget {mode = "enforce"}}
    workloads = [fw.Workload {
        name = "api"
        image = "ghcr.io/acme/api"
        runtime = forge.OnCluster {target = _k3d}
        
        slos = [forge.Slo {name = "a", availability = forge.SloAvailability {}, target = 0.99}]
    }]
})
