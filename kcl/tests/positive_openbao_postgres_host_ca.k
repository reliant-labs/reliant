"""
Positive test — Postgres storage on a `host` with a CA: the record carries the
CA source Go mounts and verifies against, and no proxy identity is needed. A
host with no CA carries none of the three keys.
"""

# kcl-args: env=prod

import forge

_hub = forge.ClusterTarget {cluster = "gke_acme_us-central1_prod", namespace = "acme-prod", platform = "amd64", connected_cluster = "hub"}

_bundle = lambda storage: any -> any {
    forge.Bundle {
        project = "acme"
        cluster_target = _hub
        openbao = forge.OpenBao {storage = storage}
        bootstrap_source = forge.GCPSecretManager {project = "acme-prod"}
    }
}

_record = lambda out: any -> any {
    [m for m in out.manifests if m.kind == "OpenBao"][0].spec.storage.postgres
}

_verified = _record(forge.render(_bundle(forge.OpenBaoPostgres {
    host = "openbao-pg-rw.db.svc"
    ca_configmap = "openbao-pg-ca"
    password = forge.BootstrapSecret {name = "openbao-pg-password-prod"}
})))

_unverified = _record(forge.render(_bundle(forge.OpenBaoPostgres {
    host = "openbao-pg-rw.db.svc"
    password = forge.BootstrapSecret {name = "openbao-pg-password-prod"}
})))

assert_ca = _verified.caConfigMap == "openbao-pg-ca" and _verified.caKey == "ca.crt"
assert_no_secret_source = "caSecret" not in _verified
assert_unset_is_absent = "caConfigMap" not in _unverified and "caSecret" not in _unverified and "caKey" not in _unverified
