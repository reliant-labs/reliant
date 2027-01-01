"""
Negative test — a credential delivery asked for as a ConfigMap: only the public admin_jwks document may be one.
"""

# expect: is defined for the admin_jwks kind only

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev", connected_cluster = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    control_plane_secrets = [forge.ControlPlaneSecret {name = "reliant-otel-auth", cluster = _k3d, object = "config_map"}]
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
