"""
Negative test — a freeze window declares both a dated and a weekly period.
"""

# expect: declare either start + end (once) or weekly_start + weekly_end

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {
        freeze = forge.Freeze {windows = [forge.FreezeWindow {name = "x", reason = "r", start = "2026-12-20", end = "2026-12-27", weekly_start = "Fri 15:00", weekly_end = "Mon 09:00"}]}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
