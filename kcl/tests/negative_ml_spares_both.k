"""
Negative test — forge.Spares: queue and standby_selector together are refused
"""

# expect: exactly one. queue for Kueue placeholders

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}
_acc = [forge.Accelerators {vendor = "nvidia"}]
_kueue = forge.Adopt {kind = "kueue", namespace = "kueue-system"}

output = forge.render(forge.Bundle {
    project = "acme", env = "prod", cluster_target = _gpu
    ml_stacks = [forge.MLStack {
        cluster = _gpu
        accelerators = _acc, queue = _kueue
        spares = [forge.Spares {queue = "q", standby_selector = {"pool" = "spare"}, nodes = 1, gpus_per_node = 8}]
    }]
})
