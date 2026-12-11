"""
Negative test — act is refused until slice 4.
"""

# expect: act ships in slice 4 of docs/proposals/ml-remediation.md; declare recommend

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _gpu
    ml_stacks = [forge.MLStack {
        cluster = _gpu
        remediation = forge.Remediation {mode = "act"}
    }]
})
