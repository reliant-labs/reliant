"""
Negative test — a KeyValueStoreRef names a store the env declares.
"""

# expect: which this environment does not declare

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_dev_kvs = forge.KeyValueStoreOnCompose {port = 16379}

output = forge.render(forge.Bundle {
    project = "acme"
    workloads = [fw.Workload {name = "api", command = ["./bin/api"], env = forge.key_value_store_env("REDIS", "queue"), runtime = forge.OnHost {}}]
})
