"""
Negative test — Profiling.goroutine_interval is whole minutes or hours, 1m to 24h,
like heap_interval.

Seconds and compound Go durations ("1h30m") are refused: the value must read
as what the process does, and the runtime raises anything below a cycle.
"""

# expect: Profiling.goroutine_interval must be whole minutes or hours between 1m and 24h

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "fixture"
    workloads = [
        fw.Workload {
            name = "api"
            image = "localhost:5050/demo"
            build = forge.GoBuild {cmd = "./cmd/demo"}
            profiling = fw.Profiling {goroutine_interval = "1h30m"}
            runtime = forge.OnCluster {target = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}}
        }
    ]
})
