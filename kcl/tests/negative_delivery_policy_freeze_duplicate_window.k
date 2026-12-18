"""
Negative test — two freeze windows of one name.
"""

# expect: Freeze.windows names a window twice

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {
        freeze = forge.Freeze {windows = [forge.FreezeWindow {name = "w", reason = "r", weekly_start = "Fri 15:00", weekly_end = "Mon 09:00"}, forge.FreezeWindow {name = "w", reason = "r", start = "2026-12-20", end = "2026-12-27"}]}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
