"""
Negative test — forge.Spares: a Kueue spare needs gpus_per_node
"""

# expect: needs gpus_per_node

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}
_acc = [forge.Accelerators {vendor = "nvidia"}]
_kueue = forge.Adopt {kind = "kueue", namespace = "kueue-system"}

output = forge.render(forge.Bundle {
    project = "acme", env = "prod", cluster_target = _gpu
    ml_stacks = [forge.MLStack {
        cluster = _gpu
        accelerators = _acc, queue = _kueue
        spares = [forge.Spares {queue = "q", nodes = 1}]
    }]
})
