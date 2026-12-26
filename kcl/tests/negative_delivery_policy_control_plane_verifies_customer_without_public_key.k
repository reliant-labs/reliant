"""
Negative test — a control plane verifies a customer key with its public half
and holds no KMS credentials, so an env that opts in to its control plane's
verification (control_plane_verifies) with a customer key must declare
public_key: without it nothing could verify, and every promotion would be
refused. (Without the opt-in, no public_key is needed:
positive_delivery_policy_control_plane_signing_without_opt_in.k.)
"""

# expect: needs public_key

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {
        signing = forge.Signing {mode = "enforce", key = "customer", key_ref = "gcpkms://projects/p/locations/l/keyRings/r/cryptoKeys/k", control_plane_verifies = True}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
