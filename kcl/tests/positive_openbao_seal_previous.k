"""
Positive test — a seal-key rotation (StaticSeal.previous): the renderer gets
both key ids and both secret ids, the new BootstrapSecret is minted like any
seal key, `forge env secrets import --to-bootstrap` knows its name, and the
render says the rotation is in progress.
"""

# kcl-args: env=prod

import forge

_bundle = forge.Bundle {
    project = "acme"
    cluster_target = forge.ClusterTarget {cluster = "gke_acme_us-central1_prod", namespace = "acme-prod", platform = "amd64", connected_cluster = "hub"}
    openbao = forge.OpenBao {
        seal = forge.StaticSeal {
            previous = forge.StaticSealKey {
                key_id = "prod-2"
                key = forge.BootstrapSecret {name = "openbao-unseal-prod-2", generate = forge.GeneratedSecret {bytes = 32, encoding = "hex"}}
            }
        }
    }
    bootstrap_source = forge.GCPSecretManager {project = "acme-prod"}
}

output = forge.render(_bundle)

_bao = output.openbao
_rec = [m for m in output.manifests if m.kind == "OpenBao"][0]

assert_ids = _rec.spec.seal == {keyID = "prod-1", previousKeyID = "prod-2"}
assert_secret_ids = _rec.spec.bootstrap.sealSecretID == "openbao-unseal-prod" and _rec.spec.bootstrap.previousSealSecretID == "openbao-unseal-prod-2"
assert_block = _bao.bootstrap.seal_secret == "openbao-unseal-prod" and _bao.bootstrap.previous_seal_secret == "openbao-unseal-prod-2"
assert_names = _bao.bootstrap_names == ["openbao-recovery-prod", "openbao-unseal-prod", "openbao-unseal-prod-2"]
assert_both_minted = sorted([k for k, _v in _bao.bootstrap_generate]) == ["openbao-unseal-prod", "openbao-unseal-prod-2"]
assert_rotation_warning = len([w for w in _bao.warnings if "mid seal-key rotation" in w]) == 1
