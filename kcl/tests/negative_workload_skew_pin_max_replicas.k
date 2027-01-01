"""
Negative test — WorkloadSkew.pin_max_replicas alone is refused too: it is
part of pinning, which is not built yet.
"""

# expect: skew.pin_max_replicas
# expect: not available yet

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "fixture"
    control_plane = forge.ControlPlane {}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api:v1", skew = forge.WorkloadSkew {pin_max_replicas = 2}, runtime = forge.OnHosted {}}]
})
