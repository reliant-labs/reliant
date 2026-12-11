"""
Negative test — a compose store needs the compose Valkey a workload runs.
"""

# expect: are on a forge.KeyValueStoreOnCompose that no workload runs

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_dev_kvs = forge.KeyValueStoreOnCompose {port = 16379}

output = forge.render(forge.Bundle {
    project = "acme"
    key_value_stores = [forge.KeyValueStore {name = "queue", runtime = _dev_kvs}]
})
