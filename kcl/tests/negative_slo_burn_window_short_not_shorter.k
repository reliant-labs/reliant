"""
Negative test — a burn window whose short window is not shorter than its long one.
"""

# expect: short must be at least 1m and shorter than long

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
        
        slos = [forge.Slo {name = "a", availability = forge.SloAvailability {}, target = 0.99, alerts = forge.SloAlerts {windows = [forge.SloBurnWindow {long = "1h", short = "1h", factor = 14.4}]}}]
    }]
})
