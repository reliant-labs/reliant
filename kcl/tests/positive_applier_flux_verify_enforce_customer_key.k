"""
Positive test — an `applier = "flux"` env that signs with a key the user
controls may ENFORCE flux_verify: forge signs each bundle it publishes for the
env's Flux with that key, and the env's OCIRepository verifies it
(spec.verify), so nothing is capped.
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "qa"
    cluster_target = _k3d
    applier = "flux"
    delivery_policy = forge.DeliveryPolicy {
        signing = forge.Signing {mode = "enforce", key = "customer", key_ref = "gcpkms://projects/p/locations/l/keyRings/r/cryptoKeys/k"}
        flux_verify = forge.Control {mode = "enforce"}
    }
    workloads = [fw.Workload {name = "api", image = "localhost:5050/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

assert_verify_kept = output.flux_delivery.flux_verify == {requested = "enforce", effective = "enforce"}
assert_signing_kept = output.flux_delivery.signing == {requested = "enforce", effective = "enforce"}
