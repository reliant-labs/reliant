"""
Negative test — a host process has no route to a cluster store.
"""

# expect: this referrer runs on the host runtime

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_dev_kvs = forge.KeyValueStoreOnCompose {port = 16379}

output = forge.render(forge.Bundle {
    project = "acme"
    key_value_stores = [forge.KeyValueStore {name = "queue", runtime = forge.OnCluster {target = _k3d}}]
    workloads = [fw.Workload {name = "api", command = ["./bin/api"], env = {REDIS_URL = forge.KeyValueStoreRef {name = "queue"}}, runtime = forge.OnHost {}}]
})
