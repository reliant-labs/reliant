"""
Negative test — an HTTPRoute reaches a workload on the admin listener's port
while the env enables admin actions. The admin port serves the control plane's
operators only, so no gateway may route it, whether the route names the
workload or its Service.
"""

# expect: route 'admin' reaches workload 'api' on port 9444
# expect: admin port forge-admin is internal: it can never be routed

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev", connected_cluster = "acme-dev"}

output = forge.render(forge.Bundle {
    project = "acme"
    control_plane = forge.ControlPlane {}
    admin_actions = forge.AdminActions {enabled = True}
    workloads = [fw.Workload {
        name = "api", image = "ghcr.io/acme/api", build = forge.GoBuild {cmd = "./cmd/acme"}
        ports = [fw.Port {name = "http", port = 8080, expose = True}]
        runtime = forge.OnCluster {target = _k3d}
    }]
    gateways = [forge.Gateway {name = "public", host = "acme.test", listeners = [forge.GatewayListener {name = "http", port = 80, protocol = "HTTP"}]}]
    http_routes = [forge.HTTPRoute {name = "admin", gateway = "public", listener = "http", service = "api", port = 9444}]
})
