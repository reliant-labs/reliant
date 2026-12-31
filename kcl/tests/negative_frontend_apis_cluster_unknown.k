"""
Negative test — a forge.ClusterWorkload names a workload this env does not declare.
The opt-in relaxes where the workload runs, never the trust rule.
"""

# expect: Frontend 'site'.apis
# expect: names a workload this environment does not declare: core -> other

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    workloads = [fw.Workload {name = "core-api", image = "ghcr.io/acme/core:v1", runtime = forge.OnCluster {target = forge.ClusterTarget {cluster = "gke_acme_prod", namespace = "acme-prod", platform = "amd64"}}}]
    control_plane = forge.ControlPlane {}
    frontends = [forge.Frontend {
        name = "site", image = "ghcr.io/acme/site", path = "site", type = "vite", public_dir = "dist"
        runtime = forge.OnHosted {}
        apis = {core = forge.ClusterWorkload {workload = "other"}}
    }]
})
