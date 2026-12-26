"""
Positive test — Signing.registry_credentials: how a control plane's verifier
logs in to a private registry other than the platform's. The release shape
records each by name only (registry, username and the NAME of the env secret
holding the token), sorted by registry host; a policy that declares none
records no key at all, so it renders as it did before the field. (Whether the
control plane advertises reads-verifier-registry-credentials needs its
answer, so that is checked at deploy, not at render.)
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

declared = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {
        signing = forge.Signing {
            mode = "enforce", key = "keyless", oidc_issuer = "https://token.actions.githubusercontent.com"
            oidc_subject = "https://github.com/acme/api/.*"
            registry_credentials = [
                forge.RegistryCredential {registry = "registry.example.com:5000", username = "verifier", secret = "EXAMPLE_VERIFY_TOKEN"}
                forge.RegistryCredential {registry = "ghcr.io", username = "acme-bot", secret = "GHCR_VERIFY_TOKEN"}
            ]
        }
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

# An env with no control plane accepts them (forge's own promote reads the
# registry with this machine's docker credentials).
self_hosted = forge.render(forge.Bundle {
    project = "demo"
    delivery_policy = forge.DeliveryPolicy {
        signing = forge.Signing {
            key = "customer", key_ref = "gcpkms://projects/p/locations/l/keyRings/r/cryptoKeys/k"
            registry_credentials = [forge.RegistryCredential {registry = "ghcr.io", username = "acme-bot", secret = "GHCR_VERIFY_TOKEN"}]
        }
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

none = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {
        signing = forge.Signing {mode = "enforce", key = "keyless", oidc_issuer = "https://token.actions.githubusercontent.com", oidc_subject = "https://github.com/acme/api/.*"}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

assert_sorted = declared.delivery_policy.signing.registry_credentials == [
    {"registry": "ghcr.io", "username": "acme-bot", "secret": "GHCR_VERIFY_TOKEN"}
    {"registry": "registry.example.com:5000", "username": "verifier", "secret": "EXAMPLE_VERIFY_TOKEN"}
]
assert_self_hosted = len(self_hosted.delivery_policy.signing.registry_credentials) == 1
assert_absent = "registry_credentials" not in none.delivery_policy.signing
