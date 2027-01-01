"""
Negative test — a plain string under a name over the wire's 253 characters is
refused, in any position (see negative_workload_env_name_invalid.k).
"""

# expect: EnvVar.name must be at most 253 characters

import forge
import forge.workloads as fw

_long = "N" * 254

output = forge.render(forge.Bundle {
    project = "demo"
    workloads = [fw.Workload {
        name = "api"
        image = "localhost:5050/api"
        env = {
            LOG_LEVEL = "info"
            "${_long}" = "x"
        }
        runtime = forge.OnCluster {target = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}}
    }]
})
