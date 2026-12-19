"""
Positive test — an `applier = "flux"` env that enforces signing with a key the
user controls keeps `enforce`: forge signs and verifies the env's images
itself, so nothing is capped. (`org_kms` enforce is refused there at render.
flux_verify, which checks bundles, keeps its mode too: forge signs each bundle
it publishes with the same key.)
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
        flux_verify = forge.Control {mode = "audit"}
    }
    workloads = [fw.Workload {name = "api", image = "localhost:5050/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

assert_signing_kept = output.flux_delivery.signing == {requested = "enforce", effective = "enforce"}
assert_verify_kept = output.flux_delivery.flux_verify == {requested = "audit", effective = "audit"}
