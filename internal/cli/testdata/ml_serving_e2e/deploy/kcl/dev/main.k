"""
dev: the candidate env. It owns the cluster's ML add-ons (cert-manager and
KServe, `forge cluster up dev`) and serves the model in namespace ml-dev.
"""

import forge
import ..serving as sv

output = forge.render(forge.Bundle {
    project = "mlserve"
    env = "dev"
    clusters = [sv.FORGE_CLUSTER]
    cluster_target = forge.ClusterTarget {cluster = sv.CLUSTER, namespace = "ml-dev"}
    ml_stacks = [sv.STACK]
    models = [sv.MODEL]
    manifests = [sv.serving("ml-dev")]
    evals = sv.EVALS
    # KServe injects the modelcar containers with no securityContext, which
    # the restricted Pod Security level forge gives a namespace refuses.
    overrides = {"Namespace/ml-dev" = {metadata.labels = {"pod-security.kubernetes.io/enforce" = "baseline"}}}
})
