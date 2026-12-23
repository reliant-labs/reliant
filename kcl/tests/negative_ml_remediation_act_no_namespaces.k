"""
Negative test — act carries actions out only in declared training
namespaces (a Role in each), so act without namespaces is refused.
"""

# expect: Remediation mode = "act" needs namespaces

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
