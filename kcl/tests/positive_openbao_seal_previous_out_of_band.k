"""
Positive test — a seal-key rotation with the bootstrap source out of band: the
unseal Secret the operator provides must hold each key under its id, so the
deploy preflight blocks until it does.
"""

# kcl-args: env=prod

import forge

_bundle = forge.Bundle {
    project = "acme"
    cluster_target = forge.ClusterTarget {cluster = "gke_acme_us-central1_prod", namespace = "acme-prod", platform = "amd64", connected_cluster = "hub"}
    openbao = forge.OpenBao {
        seal = forge.StaticSeal {
            key_id = "prod-2"
            key = forge.BootstrapSecret {name = "openbao-unseal-prod-2"}
            previous = forge.StaticSealKey {key_id = "prod-1", key = forge.BootstrapSecret {name = "openbao-unseal-prod"}}
        }
    }
}

output = forge.render(_bundle)

_unseal = [s for s in output.required_secrets if s.name == "openbao-unseal"]
assert_keys = len(_unseal) == 1 and _unseal[0].keys == ["static-key", "static-key-prod-2", "static-key-prod-1"]
