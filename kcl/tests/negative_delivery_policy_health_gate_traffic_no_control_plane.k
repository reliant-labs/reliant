"""
Negative test — require = "traffic" enforced on an env forge promotes itself:
nothing there judges a release's requests.
"""

# expect: require = "traffic"
# expect: no control_plane

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    delivery_policy = forge.DeliveryPolicy {
        health_gate = forge.HealthGate {after = ["staging"], require = "traffic"}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
