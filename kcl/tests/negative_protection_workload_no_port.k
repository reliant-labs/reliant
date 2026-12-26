"""
Negative test — forge.Protection on a hosted workload that exposes no port: it
has no platform URL, so there is nothing to gate.
"""

# expect: workload [worker] declares forge.OnHosted.protection but exposes no port

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "fixture"
    control_plane = forge.ControlPlane {}
    workloads = [fw.Workload {
        name = "worker"
        image = "ghcr.io/acme/worker:v1"
        runtime = forge.OnHosted {protection = forge.Protection {}}
    }]
})
