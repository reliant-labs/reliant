"""
Negative test — a per-action approvals override that is not enforced.
"""

# expect: AdminActionPolicy.approvals must be mode = "enforce"

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    admin_actions = forge.AdminActions {enabled = True, actions = {"OrderService.RefundOrder" = forge.AdminActionPolicy {approvals = forge.Approvals {mode = "audit"}}}}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
