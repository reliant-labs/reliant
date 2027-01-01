"""
Negative test — a compose container's environment is literals, so an external store's URL reference cannot reach it.
"""

# expect: which cannot reach a compose container

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_dev_kvs = forge.KeyValueStoreOnCompose {port = 16379}

output = forge.render(forge.Bundle {
    project = "acme"
    key_value_stores = [forge.KeyValueStore {name = "cache", runtime = forge.KeyValueStoreExternal {url = forge.ManagedSecret {name = "REDIS_URL"}}}]
    workloads = [fw.Workload {name = "sidekiq", image = _img, env = {REDIS_URL = forge.KeyValueStoreRef {name = "cache"}}, runtime = forge.OnCompose {}}]
})
