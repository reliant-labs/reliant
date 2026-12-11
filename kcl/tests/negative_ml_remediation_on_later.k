"""
Negative test — a later-slice trigger names its slice.
"""

# expect: ships in slice 7 of docs/proposals/ml-remediation.md

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _gpu
    ml_stacks = [forge.MLStack {
        cluster = _gpu
        remediation = forge.Remediation {rules = [forge.RemediationRule {on = "loss_spike", do = ["resume"]}]}
    }]
})
