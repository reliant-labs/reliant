"""
Negative test — a durable store's volume is at most 100 GiB (the generated tier schema's rule).
"""

# expect: storageGiB must be at most 100

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_dev_kvs = forge.KeyValueStoreOnCompose {port = 16379}

_bad = forge.KeyValueStore {name = "queue", storage_gib = 101, runtime = forge.OnHosted {}}
