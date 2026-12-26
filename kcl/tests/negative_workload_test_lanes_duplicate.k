"""
Negative test — a workload that names one test lane twice.
"""

# expect: test_lanes names
# expect: twice

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}, test_lanes = [forge.TestLane {name = "unit"}, forge.TestLane {name = "unit", required = True}]}]
})
