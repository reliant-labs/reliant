"""
Negative test — WorkloadSkew pinning is declared but not built yet.

Nothing keeps the previous release serving pinned sessions, so the render
refuses pin_window rather than accept a setting nothing would honour.
"""

# expect: workload 'api'
# expect: skew.pin_window
# expect: not available yet

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "fixture"
    control_plane = forge.ControlPlane {}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api:v1", skew = forge.WorkloadSkew {pin_window = "2h"}, runtime = forge.OnHosted {}}]
})
