"""
staging: the same cluster, namespace ml-staging. It receives releases by
promotion only. The test flips @@REQUIRED_GATES@@ between the eval gate's
opt-in (decision 22) and nothing (display-only).
"""

import forge
import ..serving as sv

output = forge.render(forge.Bundle {
    project = "mlserve"
    env = "staging"
    clusters = [sv.FORGE_CLUSTER]
    cluster_target = forge.ClusterTarget {cluster = sv.CLUSTER, namespace = "ml-staging"}
    models = [sv.MODEL]
    manifests = [sv.serving("ml-staging")]
    evals = sv.EVALS
    # KServe injects the modelcar containers with no securityContext, which
    # the restricted Pod Security level forge gives a namespace refuses.
    overrides = {"Namespace/ml-staging" = {metadata.labels = {"pod-security.kubernetes.io/enforce" = "baseline"}}}
    delivery_policy = forge.DeliveryPolicy {@@REQUIRED_GATES@@}
})
