"""
Negative test — a workload declares a port on the admin listener's number
while the env enables admin actions.
"""

# expect: admin port forge-admin (9444) is internal: it can never be routed
# expect: declares port [debug]

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev", connected_cluster = "acme-dev"}

output = forge.render(forge.Bundle {
    project = "acme"
    control_plane = forge.ControlPlane {}
    admin_actions = forge.AdminActions {enabled = True}
    workloads = [fw.Workload {
        name = "api", image = "ghcr.io/acme/api", build = forge.GoBuild {cmd = "./cmd/acme"}
        ports = [fw.Port {name = "http", port = 8080, expose = True}, fw.Port {name = "debug", port = 9444}]
        runtime = forge.OnCluster {target = _k3d}
    }]
})
