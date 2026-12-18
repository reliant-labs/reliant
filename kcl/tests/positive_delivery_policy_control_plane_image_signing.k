"""
Positive test — an env that delivers through a control plane may opt in to
its control plane's verification of a key the user controls
(control_plane_verifies): forge signs and attests the images at the cut, and
the control plane verifies them at its promote. A customer key declares its
public half, which is what the control plane verifies with; the shape records
it and the opt-in. (Whether the control plane advertises
enforces-image-signing needs its answer, so that is checked at deploy, not at
render.)
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}
_pem = "-----BEGIN PUBLIC KEY-----\nMFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEexample\n-----END PUBLIC KEY-----\n"

customer = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {
        signing = forge.Signing {mode = "enforce", key = "customer", key_ref = "gcpkms://projects/p/locations/l/keyRings/r/cryptoKeys/k", public_key = _pem, control_plane_verifies = True}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

keyless = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {
        signing = forge.Signing {mode = "enforce", key = "keyless", oidc_issuer = "https://token.actions.githubusercontent.com", oidc_subject = "https://github.com/acme/api/.github/workflows/release.yml@refs/heads/main", control_plane_verifies = True}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

# An audit customer key with no public key and no opt-in renders: it is
# recorded, and nothing verifies it (the deprecated form).
audit = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {
        signing = forge.Signing {mode = "audit", key = "customer", key_ref = "awskms:///alias/forge-images"}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

assert_customer = customer.delivery_policy.signing.mode == "enforce" and customer.delivery_policy.signing.key == "customer" and customer.delivery_policy.signing.public_key == _pem and customer.delivery_policy.signing.control_plane_verifies
assert_keyless = keyless.delivery_policy.signing.mode == "enforce" and keyless.delivery_policy.signing.key == "keyless" and keyless.delivery_policy.signing.control_plane_verifies
assert_audit = audit.delivery_policy.signing.mode == "audit" and not audit.delivery_policy.signing.public_key and not audit.delivery_policy.signing.control_plane_verifies
