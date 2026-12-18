"""
Negative test — an enforcing freeze on an env with no control plane: nothing judges it there yet, so it would refuse nothing.
"""

# expect: freeze is "enforce", but this env has no control_plane

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    delivery_policy = forge.DeliveryPolicy {
        freeze = forge.Freeze {windows = [forge.FreezeWindow {name = "weekend", reason = "r", weekly_start = "Fri 15:00", weekly_end = "Mon 09:00"}]}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
