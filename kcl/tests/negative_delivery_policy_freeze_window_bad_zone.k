"""
Negative test — a freeze window whose timezone is not an IANA zone name.
"""

# expect: must be an IANA time zone

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {
        freeze = forge.Freeze {windows = [forge.FreezeWindow {name = "weekend", reason = "r", weekly_start = "Fri 15:00", weekly_end = "Mon 09:00", timezone = "Eastern Time"}]}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
