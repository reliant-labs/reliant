"""
Negative test — a sleep idle window under the 5 minutes hosting sleeps after.
"""

# expect: is under 5m

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    sleep = forge.Sleep {idle = "2m"}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}}]
})
