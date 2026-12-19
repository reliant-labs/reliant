"""
Negative test — a KeyValueStoreRef key is one of url, host, port, username, password.
"""

# expect: KeyValueStoreRef.key must be one of

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_dev_kvs = forge.KeyValueStoreOnCompose {port = 16379}

_bad = forge.KeyValueStoreRef {name = "queue", key = "database"}
