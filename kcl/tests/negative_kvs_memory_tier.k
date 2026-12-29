"""
Negative test — memory_mib is one of the sizing table's tiers (the generated tier schema's rule).
"""

# expect: memoryMiB must be one of 128, 256, 512, 1024, 2048, 4096, 8192

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_dev_kvs = forge.KeyValueStoreOnCompose {port = 16379}

_bad = forge.KeyValueStore {name = "queue", memory_mib = 300, runtime = forge.OnHosted {}}
