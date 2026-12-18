"""
Negative test — a dated freeze window that ends before it starts.
"""

# expect: with start before end

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {
        freeze = forge.Freeze {windows = [forge.FreezeWindow {name = "holidays", reason = "r", start = "2027-01-03", end = "2026-12-20"}]}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
