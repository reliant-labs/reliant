"""
Negative test — a rate limit above the ceiling.
"""

# expect: AdminActions.rate_per_minute 601 is out of range

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    admin_actions = forge.AdminActions {enabled = True, rate_per_minute = 601}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
