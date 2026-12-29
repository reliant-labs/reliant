"""
Negative test — a compose container reaches the Valkey only from the same compose project.
"""

# expect: which a compose container reaches only from the same compose project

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
        fw.Workload {name = "sidekiq", image = _img, env = {REDIS_URL = forge.KeyValueStoreRef {name = "queue"}}, runtime = forge.OnCompose {file = "other/docker-compose.yml"}}
        forge.valkey_workload(_queue)
    ]
})
