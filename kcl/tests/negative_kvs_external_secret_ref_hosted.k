"""
Negative test — a hosted workload cannot read a Kubernetes Secret.
"""

# expect: a Kubernetes Secret a hosted workload cannot read

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_dev_kvs = forge.KeyValueStoreOnCompose {port = 16379}

output = forge.render(forge.Bundle {
    project = "acme"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    key_value_stores = [forge.KeyValueStore {name = "cache", runtime = forge.KeyValueStoreExternal {url = forge.SecretRef {name = "redis", key = "url"}}}]
    workloads = [fw.Workload {name = "api", image = _img, env = {REDIS_URL = forge.KeyValueStoreRef {name = "cache"}}, runtime = forge.OnHosted {}}]
})
