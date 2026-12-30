"""
Negative test — a cluster or hosted store is a Service of its name beside the workloads'.
"""

# expect: share a name with a workload

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_dev_kvs = forge.KeyValueStoreOnCompose {port = 16379}

output = forge.render(forge.Bundle {
    project = "acme"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    key_value_stores = [forge.KeyValueStore {name = "api", runtime = forge.OnHosted {}}]
    workloads = [fw.Workload {name = "api", image = _img, runtime = forge.OnHosted {}}]
})
