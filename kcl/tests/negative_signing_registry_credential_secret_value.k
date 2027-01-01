"""
Negative test — `secret` NAMES the env's secret holding the token; a token
pasted in would be committed to the repo and recorded in the release shape.
"""

# expect: secret 'ghp_abc-123' must NAME a value in the env's secret store

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    delivery_policy = forge.DeliveryPolicy {
        signing = forge.Signing {
            key = "keyless", oidc_issuer = "https://token.actions.githubusercontent.com", oidc_subject = "https://github.com/acme/api/.*"
            registry_credentials = [forge.RegistryCredential {registry = "ghcr.io", username = "acme-bot", secret = "ghp_abc-123"}]
        }
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
