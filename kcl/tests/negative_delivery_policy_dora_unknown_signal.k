"""
Negative test — a failure signal DORA does not know (a typo of obs_check_regressed).
"""

# expect: count_as_failure names

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {dora = forge.DoraPolicy {count_as_failure = ["rollback", "obs_check_failed"]}}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
