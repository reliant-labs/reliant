"""
Negative test — the dev compose Valkey binds loopback: a pod cannot reach it.
"""

# expect: a workload on the cluster runtime cannot reach it

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_dev_kvs = forge.KeyValueStoreOnCompose {port = 16379}

_queue = forge.KeyValueStore {name = "queue", runtime = _dev_kvs}
output = forge.render(forge.Bundle {
    project = "acme"
    key_value_stores = [_queue]
    workloads = [
        fw.Workload {name = "worker", kind = "worker", image = _img, env = forge.key_value_store_env("REDIS", "queue"), runtime = forge.OnCluster {target = _k3d}}
        forge.valkey_workload(_queue)
    ]
})
