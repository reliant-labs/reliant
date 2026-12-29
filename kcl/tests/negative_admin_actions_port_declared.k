"""
Negative test — a workload declares a port named forge-admin while the env
enables admin actions: the admin listener's port is forge's, and internal.
"""

# expect: admin port forge-admin (9444) is internal: it can never be routed
# expect: workload 'api' declares port [forge-admin]

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev", connected_cluster = "acme-dev"}

output = forge.render(forge.Bundle {
    project = "acme"
    control_plane = forge.ControlPlane {}
    admin_actions = forge.AdminActions {enabled = True}
    workloads = [fw.Workload {
        name = "api", image = "ghcr.io/acme/api", build = forge.GoBuild {cmd = "./cmd/acme"}
        ports = [fw.Port {name = "http", port = 8080, expose = True}, fw.Port {name = "forge-admin", port = 7000}]
        runtime = forge.OnCluster {target = _k3d}
    }]
})
