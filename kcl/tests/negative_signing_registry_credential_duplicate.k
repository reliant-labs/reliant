"""
Negative test — one credential per registry host: two would leave which one
the verifier logs in with to the order of a list.
"""

# expect: Signing.registry_credentials names ghcr.io more than once: one credential per registry host

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    delivery_policy = forge.DeliveryPolicy {
        signing = forge.Signing {
            key = "keyless", oidc_issuer = "https://token.actions.githubusercontent.com", oidc_subject = "https://github.com/acme/api/.*"
            registry_credentials = [
                forge.RegistryCredential {registry = "ghcr.io", username = "acme-bot", secret = "GHCR_VERIFY_TOKEN"}
                forge.RegistryCredential {registry = "ghcr.io", username = "other-bot", secret = "GHCR_OTHER_TOKEN"}
            ]
        }
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
