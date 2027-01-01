"""
Negative test — an admin role that is not lower_snake: actions name roles as lower_snake in their proto.
"""

# expect: AdminActions.roles keys [Support] are not lower_snake

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    admin_actions = forge.AdminActions {enabled = True, roles = {Support = forge.AdminRole {members = ["ana@acme.test"]}}}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
