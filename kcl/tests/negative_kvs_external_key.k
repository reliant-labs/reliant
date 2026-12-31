"""
Negative test — a store forge does not run is one URL.
"""

# expect: which is one URL: reference `url` alone

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_dev_kvs = forge.KeyValueStoreOnCompose {port = 16379}

output = forge.render(forge.Bundle {
    project = "acme"
    key_value_stores = [forge.KeyValueStore {name = "cache", runtime = forge.KeyValueStoreExternal {url = forge.ManagedSecret {name = "REDIS_URL"}}}]
    workloads = [fw.Workload {name = "api", command = ["./bin/api"], env = forge.key_value_store_env("REDIS", "cache"), runtime = forge.OnHost {}}]
})
