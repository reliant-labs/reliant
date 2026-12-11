"""
Negative test — act is carried out by the executor, so act with
executor = False is refused.
"""

# expect: Remediation mode = "act" with executor = False

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _gpu
    ml_stacks = [forge.MLStack {
        cluster = _gpu
        remediation = forge.Remediation {mode = "act", namespaces = ["research"], executor = False}
    }]
})
