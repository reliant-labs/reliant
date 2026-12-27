"""
Negative test — forge.Spares: nodes must be at least 1
"""

# expect: Spares nodes 0 must be 1 or more

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}
_acc = [forge.Accelerators {vendor = "nvidia"}]
_kueue = forge.Adopt {kind = "kueue", namespace = "kueue-system"}

output = forge.render(forge.Bundle {
    project = "acme", env = "prod", cluster_target = _gpu
    ml_stacks = [forge.MLStack {
        cluster = _gpu
        spares = [forge.Spares {standby_selector = {"pool" = "spare"}, nodes = 0}]
    }]
})
