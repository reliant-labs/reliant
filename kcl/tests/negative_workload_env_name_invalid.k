"""
Negative test — a plain string under a name the wire refuses is refused, in
any position. A plain entry is written without a tiers.EnvVar (render.k,
_env_is_plain), so the name rule must be what sends this one to the schema.
"""

# expect: EnvVar.name must match

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "demo"
    workloads = [fw.Workload {
        name = "api"
        image = "localhost:5050/api"
        env = {
            LOG_LEVEL = "info"
            "LOG-FORMAT" = "json"
        }
        runtime = forge.OnCluster {target = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}}
    }]
})
