"""
Negative test — the hourly budget is not negative.
"""

# expect: max_actions_per_hour -1 must be 0 or more

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _gpu
    ml_stacks = [forge.MLStack {
        cluster = _gpu
        remediation = forge.Remediation {max_actions_per_hour = -1}
    }]
})
