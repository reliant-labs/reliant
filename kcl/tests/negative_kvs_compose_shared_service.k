"""
Negative test — one compose Valkey runs one store.
"""

# expect: runs more than one store

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_dev_kvs = forge.KeyValueStoreOnCompose {port = 16379}

_queue = forge.KeyValueStore {name = "queue", runtime = _dev_kvs}
output = forge.render(forge.Bundle {
    project = "acme"
    key_value_stores = [_queue, forge.KeyValueStore {name = "cache", mode = "cache", runtime = _dev_kvs}]
    workloads = [forge.valkey_workload(_queue)]
})
