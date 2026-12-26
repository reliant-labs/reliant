"""
Positive test — a health gate's soak and its "ran" proof render beside the
envs it follows; a gate that declares neither renders neither key, so it
renders (and hashes) as it did before them.
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {
        health_gate = forge.HealthGate {after = ["staging"], min_soak = "1h30m", require = "ran"}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

_plain = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {
        health_gate = forge.HealthGate {after = ["staging"], require = "healthy"}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

_g = output.delivery_policy.health_gate
assert_soak = _g.min_soak == "1h30m"
assert_ran = _g.require == "ran"
assert_after = _g.after == ["staging"]
assert_plain_has_no_new_keys = "min_soak" not in _plain.delivery_policy.health_gate and "require" not in _plain.delivery_policy.health_gate
