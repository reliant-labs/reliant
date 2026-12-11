"""
Negative test — rule 'hang' cannot take do 'cordon_node'.
"""

# expect: a hang names a run, not a node

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _gpu
    ml_stacks = [forge.MLStack {
        cluster = _gpu
        remediation = forge.Remediation {rules = [forge.RemediationRule {on = "hang", do = ["cordon_node"]}]}
    }]
})
