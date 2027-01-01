"""
Positive test — an access_token GeneratedSecret in a HostedStore source renders
its scopes and lifetime into the source record (what the shape projects for the
control plane to mint on approval), and its name floats: no pin.
"""

# kcl-args: env=prod

import forge

_daemon = forge.ClusterTarget {cluster = "gke_acme_us-central1-a_prod-daemon", namespace = "env-13b10699", platform = "amd64", connected_cluster = "prod-daemon"}

_tok = forge.GeneratedSecret {kind = "access_token", scopes = ["obs:read", "deploy:config:read"], ttl_days = 14}
assert_token = _tok.kind == "access_token" and _tok.scopes == ["obs:read", "deploy:config:read"] and _tok.ttl_days == 14

_out = forge.render(forge.Bundle {
    project = "fixture"
    cluster_target = _daemon
    control_plane = forge.ControlPlane {}
    external_secrets_operators = [forge.ExternalSecretsOperator {cluster = _daemon}]
    required_secrets = [
        forge.ExternalSecret {
            name = "cp-read"
            namespace = "env-13b10699"
            keys = ["token"]
            source = forge.StoreSource {
                store = forge.HostedStore {org = "55949942-3ee9-4cfc-bb7c-817bdba75186", env_id = "13b10699-40f1-4b19-b273-4b36a9977cc9"}
                data = {"token" = "CP_READ"}
                generate = {"CP_READ" = _tok}
            }
        }
    ]
})

_gen = [s for s in _out.required_secrets if s.name == "cp-read"][0].source.generate["CP_READ"]
assert_rendered = _gen.kind == "access_token" and _gen.scopes == ["obs:read", "deploy:config:read"] and _gen.ttl_days == 14
_es = [x for x in _out.manifests if x.kind == "ExternalSecret"][0]
assert_floating = "version" not in _es.spec.data[0].remoteRef
