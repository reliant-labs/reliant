"""
Negative test — forge.Spares: a standby spare cannot prepull
"""

# expect: standby_selector cannot prepull

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}
_acc = [forge.Accelerators {vendor = "nvidia"}]
_kueue = forge.Adopt {kind = "kueue", namespace = "kueue-system"}

output = forge.render(forge.Bundle {
    project = "acme", env = "prod", cluster_target = _gpu
    ml_stacks = [forge.MLStack {
        cluster = _gpu
        spares = [forge.Spares {standby_selector = {"pool" = "spare"}, nodes = 1, prepull = True, image = "acme/train@sha256:0d8f3bb3c5b9e5a1c1b3a0f4c2d6e8f0a1b2c3d4e5f60718293a4b5c6d7e8f90"}]
    }]
})
