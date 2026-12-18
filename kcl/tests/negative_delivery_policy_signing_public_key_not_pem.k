"""
Negative test — signing.public_key is a PEM public key; anything else (a KMS
URI, a bare string, key material of another kind) is refused before it
reaches a verifier.
"""

# expect: must be a PEM public key

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    delivery_policy = forge.DeliveryPolicy {
        signing = forge.Signing {mode = "audit", key = "customer", key_ref = "awskms:///alias/forge-images", public_key = "not-a-pem-public-key"}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
