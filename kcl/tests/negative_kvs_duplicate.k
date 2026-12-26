"""
Negative test — two stores of one name: a KeyValueStoreRef names one.
"""

# expect: a key-value store name is declared twice

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_dev_kvs = forge.KeyValueStoreOnCompose {port = 16379}

output = forge.render(forge.Bundle {
    project = "acme"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    key_value_stores = [
        forge.KeyValueStore {name = "queue", runtime = forge.OnHosted {}}
        forge.KeyValueStore {name = "queue", mode = "cache", runtime = forge.OnHosted {}}
    ]
})
