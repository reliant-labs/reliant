"""
Negative test — an env with no control plane cannot ENFORCE signing with the
org's KMS key (the default key model): only a control plane holds it, so
nothing could sign. The refusal names the keys forge can sign images with.
"""

# expect: sets signing to enforce, but this env has no control_plane
# expect: signing.key = "customer" or "keyless"

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    delivery_policy = forge.DeliveryPolicy {
        signing = forge.Signing {mode = "enforce"}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
