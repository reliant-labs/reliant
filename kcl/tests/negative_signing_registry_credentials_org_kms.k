"""
Negative test — registry credentials are for verifying images, which only a
customer key or keyless signing does; the org_kms key signs bundles.
"""

# expect: Signing.registry_credentials is set, but key = "org_kms" verifies no image

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {
        signing = forge.Signing {
            registry_credentials = [forge.RegistryCredential {registry = "ghcr.io", username = "acme-bot", secret = "GHCR_VERIFY_TOKEN"}]
        }
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
