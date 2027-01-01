"""
Negative test — a burn window in days: the evaluator reads Go durations, so 72h, not 3d.
"""

# expect: must be durations in s, m and h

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
        
        slos = [forge.Slo {name = "a", availability = forge.SloAvailability {}, target = 0.99, alerts = forge.SloAlerts {windows = [forge.SloBurnWindow {long = "3d", short = "6h", factor = 1}]}}]
    }]
})
