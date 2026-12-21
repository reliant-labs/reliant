"""
Negative test — notify names receivers, never channels (R8).
"""

# expect: must be receiver NAMES

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _gpu
    ml_stacks = [forge.MLStack {
        cluster = _gpu
        remediation = forge.Remediation {notify = ["slack:#training-oncall"]}
    }]
})
