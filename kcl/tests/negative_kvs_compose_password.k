"""
Negative test — the dev Valkey password is written into the URL unescaped, so it is URL-safe.
"""

# expect: KeyValueStoreOnCompose.password must be 8..128 URL-safe characters

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_dev_kvs = forge.KeyValueStoreOnCompose {port = 16379}

_bad = forge.KeyValueStoreOnCompose {port = 16379, password = "p@ss word"}
