"""
Negative test — release_health.services refuses: skip = ["latency", "latency"]
"""

# expect: ReleaseHealthService.skip names a finding twice

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    release_health = forge.ReleaseHealth {services = {"api": forge.ReleaseHealthService {skip = ["latency", "latency"]}}}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
