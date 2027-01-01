"""
Negative test — a per-action bulk cap above the hard cap.
"""

# expect: AdminActionPolicy.bulk_max_rows 2000 is out of range

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    admin_actions = forge.AdminActions {enabled = True, actions = {"OrderService.RefundOrder" = forge.AdminActionPolicy {bulk_max_rows = 2000}}}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
