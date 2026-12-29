"""
Positive test — an env with no control plane may ENFORCE signing with a key
the user controls: forge signs the images its cut pushes with a customer key
or keyless Sigstore and verifies them at promote. The declaration is recorded
as asked.
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

customer = forge.render(forge.Bundle {
    project = "demo"
    delivery_policy = forge.DeliveryPolicy {
        signing = forge.Signing {mode = "enforce", key = "customer", key_ref = "awskms:///alias/forge-images"}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

keyless = forge.render(forge.Bundle {
    project = "demo"
    delivery_policy = forge.DeliveryPolicy {
        signing = forge.Signing {mode = "enforce", key = "keyless", oidc_issuer = "https://token.actions.githubusercontent.com", oidc_subject = "https://github.com/acme/api/.github/workflows/release.yml@refs/heads/main"}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

assert_customer_enforced = customer.delivery_policy.signing.mode == "enforce" and customer.delivery_policy.signing.key == "customer" and customer.delivery_policy.signing.key_ref == "awskms:///alias/forge-images"
assert_keyless_enforced = keyless.delivery_policy.signing.mode == "enforce" and keyless.delivery_policy.signing.key == "keyless"
# Bundles are still unsigned there: flux_verify stays off.
assert_flux_verify_off = customer.delivery_policy.flux_verify.mode == "off"
