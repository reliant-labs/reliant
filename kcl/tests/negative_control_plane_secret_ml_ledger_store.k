"""
Negative test — an ml_ledger_token delivered through the env's secret store:
store delivery is defined for the telemetry token only, so the control plane
would never write it there.
"""

# expect: is defined for kind telemetry_token only

import forge

_prod = forge.ClusterTarget {cluster = "gke_acme_prod", namespace = "ml", connected_cluster = "acme-prod", platform = "amd64"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    cluster_target = _prod
    control_plane_secrets = [forge.ControlPlaneSecret {
        name = "reliant-ml-ledger"
        cluster = _prod
        kind = "ml_ledger_token"
        delivery = "store"
        store = forge.HostedStore {org = "o", env_id = "e"}
    }]
})
