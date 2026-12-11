"""
Negative test — a sleep idle window that is not whole minutes or hours.
"""

# expect: must be whole minutes or hours

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    sleep = forge.Sleep {idle = "900s"}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnHosted {}}]
})
