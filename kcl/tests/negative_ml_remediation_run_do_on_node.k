"""
Negative test — rule 'gpu_error' cannot take do 'restart_workers'.
"""

# expect: acts on a run trigger

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _gpu
    ml_stacks = [forge.MLStack {
        cluster = _gpu
        remediation = forge.Remediation {rules = [forge.RemediationRule {on = "gpu_error", do = ["restart_workers"]}]}
    }]
})
