"""
Negative test — a hosted store needs a control plane to publish to.
"""

# expect: which needs control_plane = forge.ControlPlane {}

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_dev_kvs = forge.KeyValueStoreOnCompose {port = 16379}

output = forge.render(forge.Bundle {
    project = "acme"
    key_value_stores = [forge.KeyValueStore {name = "queue", runtime = forge.OnHosted {}}]
})
