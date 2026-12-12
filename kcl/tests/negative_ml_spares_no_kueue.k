"""
Negative test — forge.Spares: a Kueue spare without Kueue in the queue slot names the standby fallback
"""

# expect: its queue slot is not Kueue

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}
_acc = [forge.Accelerators {vendor = "nvidia"}]
_kueue = forge.Adopt {kind = "kueue", namespace = "kueue-system"}

output = forge.render(forge.Bundle {
    project = "acme", env = "prod", cluster_target = _gpu
    ml_stacks = [forge.MLStack {
        cluster = _gpu
        accelerators = _acc
        spares = [forge.Spares {queue = "q", nodes = 1, gpus_per_node = 8}]
    }]
})
