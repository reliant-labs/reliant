"""
Positive test — a source on the store's own context stays granted even when
only a ControlPlaneSecret names that cluster (so the SecretStore's id and the
store's id are derived differently). The same context is the same cluster.
"""

# kcl-args: env=prod

import forge

_hub = forge.ClusterTarget {cluster = "gke_hub", namespace = "hub", platform = "amd64"}

_out = forge.render(forge.Bundle {
    project = "fixture"
    cluster_target = _hub
    control_plane = forge.ControlPlane {}
    openbao = forge.OpenBao {}
    external_secrets_operators = [forge.ExternalSecretsOperator {cluster = _hub}]
    control_plane_secrets = [forge.ControlPlaneSecret {
        name = "hub-token"
        kind = "telemetry_token"
        cluster = forge.ClusterTarget {cluster = "gke_hub", namespace = "hub", platform = "amd64", connected_cluster = "hub"}
    }]
    required_secrets = [forge.ExternalSecret {
        name = "s"
        namespace = "hub"
        keys = ["k"]
        source = forge.StoreSource {store = forge.OpenBaoStore {}, data = {"k" = "A_NAME"}}
    }]
})

_access = [m for m in _out.manifests if m.kind == "OpenBao"][0].spec.access

assert_still_granted = [b.names for b in _access.bindings] == [["A_NAME"]]
assert_no_remote_warning = len([w for w in _out.openbao.warnings if "does not trust it" in w]) == 0
