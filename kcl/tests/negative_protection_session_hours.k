"""
Negative test — a Protection session longer than 30 days.
"""

# expect: Protection.session_hours 721 must be 1..720

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "fixture"
    control_plane = forge.ControlPlane {}
    frontends = [forge.Frontend {
        name = "site", image = "ghcr.io/acme/site", path = "site", type = "vite", public_dir = "dist"
        runtime = forge.OnHosted {protection = forge.Protection {session_hours = 721}}
    }]
})
