"""
render contract — a forge.MLStack declaring forge.Remediation with its
defaults (recommend). The policy lands in `ml_remediation` and, as R9 of
docs/proposals/ml-remediation.md settles, as the ConfigMap
forge-ml-remediation (data policy.json, the same document as compact JSON)
in `manifests`, on the stack's cluster in its namespace, which the env
already renders, so no second Namespace. No executor.
"""
# kcl-args: env="prod"

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "acme-prod", platform = "amd64"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _gpu
    ml_stacks = [forge.MLStack {cluster = _gpu, remediation = forge.Remediation {}}]
})
