"""
Negative test — the operator-key Secret declared by hand: it is derived from Bundle.admin_actions.
"""

# expect: have kind admin_jwks

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    control_plane_secrets = [forge.ControlPlaneSecret {name = "forge-admin-jwks", cluster = _k3d, namespace = "demo-dev", kind = "admin_jwks"}]
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
