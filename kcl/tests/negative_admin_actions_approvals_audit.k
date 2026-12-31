"""
Negative test — audited approvals on admin actions: an audited rule asks nobody before an action runs.
"""

# expect: AdminActions.approvals must be mode = "enforce"

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    admin_actions = forge.AdminActions {enabled = True, approvals = forge.Approvals {required = 1}}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
