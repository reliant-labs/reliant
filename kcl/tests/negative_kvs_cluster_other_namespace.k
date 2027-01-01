"""
Negative test — a cluster store is reached only from a pod in its namespace.
"""

# expect: is on forge.OnCluster in k3d-acme/acme-data

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_dev_kvs = forge.KeyValueStoreOnCompose {port = 16379}

output = forge.render(forge.Bundle {
    project = "acme"
    required_secrets = [forge.ExternalSecret {name = "forge-kvs-queue", namespace = "acme-data", keys = forge.KEY_VALUE_STORE_REF_KEYS}]
    key_value_stores = [forge.KeyValueStore {name = "queue", namespace = "acme-data", runtime = forge.OnCluster {target = _k3d}}]
    workloads = [fw.Workload {name = "worker", kind = "worker", image = _img, env = {REDIS_URL = forge.KeyValueStoreRef {name = "queue"}}, runtime = forge.OnCluster {target = _k3d}}]
})
