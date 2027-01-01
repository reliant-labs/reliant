"""
Positive test — keyless signing lets an `applier = "flux"` env enforce
flux_verify too: forge signs the bundle with the run's OIDC identity and the
env's Flux checks it against the identity the policy trusts.
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "qa"
    cluster_target = _k3d
    applier = "flux"
    delivery_policy = forge.DeliveryPolicy {
        signing = forge.Signing {mode = "audit", key = "keyless", oidc_issuer = "https://token.actions.githubusercontent.com", oidc_subject = "https://github.com/acme/api/.*"}
        flux_verify = forge.Control {mode = "enforce"}
    }
    workloads = [fw.Workload {name = "api", image = "localhost:5050/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

assert_verify_kept = output.flux_delivery.flux_verify == {requested = "enforce", effective = "enforce"}
