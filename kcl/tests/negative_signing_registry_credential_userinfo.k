"""
Negative test — a registry host carries no user: the username is its own
field, and the token is a secret's NAME.
"""

# expect: RegistryCredential.registry 'acme-bot@ghcr.io' must be a registry host

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    delivery_policy = forge.DeliveryPolicy {
        signing = forge.Signing {
            key = "keyless", oidc_issuer = "https://token.actions.githubusercontent.com", oidc_subject = "https://github.com/acme/api/.*"
            registry_credentials = [forge.RegistryCredential {registry = "acme-bot@ghcr.io", username = "acme-bot", secret = "GHCR_VERIFY_TOKEN"}]
        }
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
