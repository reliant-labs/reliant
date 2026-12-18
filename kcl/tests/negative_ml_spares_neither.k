"""
Negative test — forge.Spares: neither queue nor standby_selector is refused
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
        spares = [forge.Spares {nodes = 1}]
    }]
})
