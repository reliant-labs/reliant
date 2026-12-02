"""
Negative test — a durable store's volume may not be below three times its maxmemory (the generated tier schema's rule).
"""

# expect: storageGiB 14 is too small for memoryMiB 8192

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_dev_kvs = forge.KeyValueStoreOnCompose {port = 16379}

_bad = forge.KeyValueStore {name = "queue", memory_mib = 8192, storage_gib = 14, runtime = forge.OnHosted {}}
