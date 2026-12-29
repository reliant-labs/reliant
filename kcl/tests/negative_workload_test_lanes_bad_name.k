"""
Negative test — a test lane named as no captured lane can be (a ':' is not a
path segment character, so `forge test capture --lane` refuses it).
"""

# expect: is not a lane name

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}, test_lanes = [forge.TestLane {name = "test:short"}]}]
})
