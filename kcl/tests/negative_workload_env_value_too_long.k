"""
Negative test — a plain string over the wire's 32768 characters is refused, in
any position (see negative_workload_env_name_invalid.k).
"""

# expect: EnvVar.value must be at most 32768 characters

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "demo"
    workloads = [fw.Workload {
        name = "api"
        image = "localhost:5050/api"
        env = {
            LOG_LEVEL = "info"
            BLOB = "x" * 32769
        }
        runtime = forge.OnCluster {target = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}}
    }]
})
