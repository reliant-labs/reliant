"""
Negative test — a burn window longer than the SLO's own window.
"""

# expect: a burn window is longer than the SLO's 7d window

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {}
    workloads = [fw.Workload {
        name = "api"
        image = "ghcr.io/acme/api"
        runtime = forge.OnCluster {target = _k3d}
        
        slos = [forge.Slo {name = "a", availability = forge.SloAvailability {}, target = 0.99, window = "7d", alerts = forge.SloAlerts {windows = [forge.SloBurnWindow {long = "200h", short = "6h", factor = 1}]}}]
    }]
})
