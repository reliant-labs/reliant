"""
Negative test — after is a duration.
"""

# expect: after '5 minutes' must be a duration

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _gpu
    ml_stacks = [forge.MLStack {
        cluster = _gpu
        remediation = forge.Remediation {rules = [forge.RemediationRule {on = "node_lost", do = ["replace"], after = "5 minutes"}]}
    }]
})
