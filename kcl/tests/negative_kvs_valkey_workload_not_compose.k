"""
Negative test — forge.valkey_workload runs a compose store only.
"""

# expect: forge.valkey_workload runs the dev compose Valkey

import forge
import forge.workloads as fw

_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_dev_kvs = forge.KeyValueStoreOnCompose {port = 16379}

_bad = forge.valkey_workload(forge.KeyValueStore {name = "queue", runtime = forge.OnHosted {}})
