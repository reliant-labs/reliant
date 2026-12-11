"""
Negative test — one rule per trigger.
"""

# expect: declares rules for [gpu_error] twice

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _gpu
    ml_stacks = [forge.MLStack {
        cluster = _gpu
        remediation = forge.Remediation {rules = [forge.RemediationRule {on = "gpu_error", do = ["resume"]}, forge.RemediationRule {on = "gpu_error", do = ["replace"]}]}
    }]
})
