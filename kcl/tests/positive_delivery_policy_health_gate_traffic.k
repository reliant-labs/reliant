"""
Positive test — require = "traffic" renders beside the envs it follows, and an
env with no control plane may audit it.
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}
_api = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {
        health_gate = forge.HealthGate {after = ["staging"], require = "traffic"}
    }
    workloads = _api
})

_audit = forge.render(forge.Bundle {
    project = "demo"
    delivery_policy = forge.DeliveryPolicy {
        health_gate = forge.HealthGate {mode = "audit", after = ["staging"], require = "traffic"}
    }
    workloads = _api
})

assert_traffic = output.delivery_policy.health_gate.require == "traffic"
assert_audit_without_control_plane = _audit.delivery_policy.health_gate.require == "traffic"
