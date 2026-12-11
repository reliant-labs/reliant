"""
Negative test — an ml_remediate_key is derived from an executor's
credential = "key", never declared by hand.
"""

# expect: That kind is DERIVED from an ML remediation executor

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml", connected_cluster = "h100"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _gpu
    control_plane = forge.ControlPlane {endpoint = "https://cp.example.com"}
    control_plane_secrets = [forge.ControlPlaneSecret {name = "my-key", cluster = _gpu, kind = "ml_remediate_key"}]
})
