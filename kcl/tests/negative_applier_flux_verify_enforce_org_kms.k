"""
Negative test — an `applier = "flux"` env cannot enforce flux_verify with the
org's key: only a control plane holds it, so nothing would sign the env's
bundles and its Flux would refuse every release. The refusal names the way
out: sign with a customer key or keyless.
"""

# expect: sets flux_verify to enforce, but this env has no control_plane
# expect: forge signs each bundle it publishes and that Flux verifies it

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "qa"
    cluster_target = _k3d
    applier = "flux"
    delivery_policy = forge.DeliveryPolicy {
        signing = forge.Signing {mode = "audit"}
        flux_verify = forge.Control {mode = "enforce"}
    }
    workloads = [fw.Workload {name = "api", image = "localhost:5050/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
