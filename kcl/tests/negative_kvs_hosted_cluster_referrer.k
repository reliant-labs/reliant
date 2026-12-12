"""
Negative test — a hosted store's credential exists only in the platform's namespace.
"""

# expect: is on forge.OnHosted, whose credential only exists in the platform's namespace

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_dev_kvs = forge.KeyValueStoreOnCompose {port = 16379}

output = forge.render(forge.Bundle {
    project = "acme"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    key_value_stores = [forge.KeyValueStore {name = "queue", runtime = forge.OnHosted {}}]
    workloads = [fw.Workload {name = "worker", kind = "worker", image = _img, env = forge.key_value_store_env("REDIS", "queue"), runtime = forge.OnCluster {target = _k3d}}]
})
