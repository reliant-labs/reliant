"""
Negative test — slice 7: loss spike only rewinds.
"""

# expect: a loss spike's only action is

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _gpu
    ml_stacks = [forge.MLStack {
        cluster = _gpu
        remediation = forge.Remediation {rules = [forge.RemediationRule {on = "loss_spike", do = ["rewind", "resume"]}]}
    }]
})
