"""
Negative test — slice 7: skip data needs rewind.
"""

# expect: skip_data is a rewind's

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _gpu
    ml_stacks = [forge.MLStack {
        cluster = _gpu
        remediation = forge.Remediation {rules = [forge.RemediationRule {on = "gpu_error", do = ["replace"], skip_data = True}]}
    }]
})
