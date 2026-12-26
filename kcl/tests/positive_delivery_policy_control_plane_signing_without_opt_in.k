"""
Positive test — COMPATIBILITY. An env with a control plane that declares
signing with a customer key or keyless Sigstore, and does not opt in to the
control plane's verification (control_plane_verifies), renders exactly as it
did before that opt-in existed: an enforcing customer key needs no
public_key, and the shape records the control as declared. (It is deprecated:
forge warns at render and at the cut.)
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

customer = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {
        signing = forge.Signing {mode = "enforce", key = "customer", key_ref = "gcpkms://projects/p/locations/l/keyRings/r/cryptoKeys/k"}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

keyless = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {
        signing = forge.Signing {mode = "enforce", key = "keyless", oidc_issuer = "https://token.actions.githubusercontent.com", oidc_subject = "https://github.com/acme/api/.*"}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

assert_customer = customer.delivery_policy.signing.mode == "enforce" and customer.delivery_policy.signing.key == "customer" and not customer.delivery_policy.signing.public_key and not customer.delivery_policy.signing.control_plane_verifies
assert_keyless = keyless.delivery_policy.signing.mode == "enforce" and keyless.delivery_policy.signing.key == "keyless" and not keyless.delivery_policy.signing.control_plane_verifies
