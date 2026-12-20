"""
Positive test — existing caller gate names stay valid beside the new controls.
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {
        required_gates = forge.RequiredGates {names = ["deploy_freeze", "promotion_approvals", "promotion_soak"]}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

assert_existing_gate_names = output.delivery_policy.required_gates.names == ["deploy_freeze", "promotion_approvals", "promotion_soak"]
