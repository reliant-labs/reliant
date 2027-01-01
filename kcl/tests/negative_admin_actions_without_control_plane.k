"""
Negative test — admin actions enabled on an env with no control plane: nothing could authorize, audit or sign an action there.
"""

# expect: Bundle.admin_actions is enabled, but this env has no control_plane

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    admin_actions = forge.AdminActions {enabled = True}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
