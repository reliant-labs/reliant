"""
Negative test — a hosted frontend's forge.ClusterWorkload names a HOST process.
It admits a cluster workload, not a process on your machine.
"""

# expect: Frontend 'site'.apis
# expect: does not run on the hosted runtime

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    workloads = [fw.Workload {name = "core-api", build = forge.GoBuild {cmd = "./cmd/core"}, runtime = forge.OnHost {listen_ports = [8085]}}]
    control_plane = forge.ControlPlane {}
    frontends = [forge.Frontend {
        name = "site", image = "ghcr.io/acme/site", path = "site", type = "vite", public_dir = "dist"
        runtime = forge.OnHosted {}
        apis = {core = forge.ClusterWorkload {workload = "core-api"}}
    }]
})
