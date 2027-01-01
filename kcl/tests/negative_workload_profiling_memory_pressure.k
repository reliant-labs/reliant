"""
Negative test — Profiling.memory_pressure_percent is 0 (off) or 1..100.

It is a share of the process's memory limit: above 100 the capture could
never fire, and a negative share means nothing.
"""

# expect: Profiling.memory_pressure_percent must be 0 (off) or 1..100

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "fixture"
    workloads = [
        fw.Workload {
            name = "api"
            image = "localhost:5050/demo"
            build = forge.GoBuild {cmd = "./cmd/demo"}
            profiling = fw.Profiling {memory_pressure_percent = 120}
            runtime = forge.OnCluster {target = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}}
        }
    ]
})
