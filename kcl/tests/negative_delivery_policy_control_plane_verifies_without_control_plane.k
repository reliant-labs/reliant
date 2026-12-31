"""
Negative test — control_plane_verifies opts in to a control plane's
verification, so an env with no control plane cannot set it: forge itself
signs and verifies that env's images.
"""

# expect: sets control_plane_verifies, but this env has no control_plane

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    delivery_policy = forge.DeliveryPolicy {
        signing = forge.Signing {mode = "enforce", key = "keyless", oidc_issuer = "https://token.actions.githubusercontent.com", oidc_subject = "https://github.com/acme/api/.*", control_plane_verifies = True}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
