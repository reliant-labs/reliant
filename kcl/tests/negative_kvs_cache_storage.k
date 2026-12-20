"""
Negative test — a cache persists nothing, so it takes no volume (the generated tier schema's rule).
"""

# expect: cache mode persists nothing

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_dev_kvs = forge.KeyValueStoreOnCompose {port = 16379}

_bad = forge.KeyValueStore {name = "sessions", mode = "cache", storage_gib = 4, runtime = forge.OnHosted {}}
