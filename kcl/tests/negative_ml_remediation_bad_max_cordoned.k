"""
Negative test — max_cordoned is N% or a count.
"""

# expect: max_cordoned 'ten' must be a percentage

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _gpu
    ml_stacks = [forge.MLStack {
        cluster = _gpu
        remediation = forge.Remediation {max_cordoned = "ten"}
    }]
})
