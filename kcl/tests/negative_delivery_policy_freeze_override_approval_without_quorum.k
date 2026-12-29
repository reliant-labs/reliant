"""
Negative test — a freeze override that needs approval on an env whose approvals ask nobody beyond the requester.
"""

# expect: needs approvals that enforce a quorum beyond the requester

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {
        freeze = forge.Freeze {override = "approval", windows = [forge.FreezeWindow {name = "w", reason = "r", weekly_start = "Fri 15:00", weekly_end = "Mon 09:00"}]}
        approvals = forge.Approvals {mode = "enforce"}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
