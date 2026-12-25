"""
Negative test — an OnHosted frontend names a workload on a CLUSTER plainly.
Reaching one is opt-in (forge.ClusterWorkload); a plain name stays refused.
"""

# expect: Frontend 'site'.apis
# expect: does not run on the hosted runtime

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    workloads = [fw.Workload {name = "core-api", image = "ghcr.io/acme/core:v1", runtime = forge.OnCluster {target = forge.ClusterTarget {cluster = "gke_acme_prod", namespace = "acme-prod", platform = "amd64"}}}]
    control_plane = forge.ControlPlane {}
    frontends = [forge.Frontend {
        name = "site", image = "ghcr.io/acme/site", path = "site", type = "vite", public_dir = "dist"
        runtime = forge.OnHosted {}
        apis = {core = "core-api"}
    }]
})
