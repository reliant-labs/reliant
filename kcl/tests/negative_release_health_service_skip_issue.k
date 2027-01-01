"""
Negative test — release_health.services refuses: skip = ["new_issue"]. An
absolute finding (an issue, an alert, a restart, a probe) is judged for every
service; only a service's own comparisons can be skipped.
"""

# expect: ReleaseHealthService.skip names

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    release_health = forge.ReleaseHealth {services = {"api": forge.ReleaseHealthService {skip = ["new_issue"]}}}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
