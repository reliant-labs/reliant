"""
Negative test — a hosted workload cannot reach the dev compose Valkey.
"""

# expect: a workload on the hosted runtime cannot reach it

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_dev_kvs = forge.KeyValueStoreOnCompose {port = 16379}

_queue = forge.KeyValueStore {name = "queue", runtime = _dev_kvs}
output = forge.render(forge.Bundle {
    project = "acme"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    key_value_stores = [_queue]
    workloads = [
        fw.Workload {name = "api", image = _img, env = forge.key_value_store_env("REDIS", "queue"), runtime = forge.OnHosted {}}
        forge.valkey_workload(_queue)
    ]
})
