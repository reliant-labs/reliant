"""
Negative test — a store's name must be an RFC-1123 label starting with a letter.
"""

# expect: KeyValueStore.name '1queue' must be an RFC-1123 label

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_dev_kvs = forge.KeyValueStoreOnCompose {port = 16379}

_bad = forge.KeyValueStore {name = "1queue", runtime = forge.OnHosted {}}
