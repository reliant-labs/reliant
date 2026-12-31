"""
Negative test — Protection.modes naming a mode twice.
"""

# expect: lists a mode twice

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "fixture"
    control_plane = forge.ControlPlane {}
    frontends = [forge.Frontend {
        name = "site", image = "ghcr.io/acme/site", path = "site", type = "vite", public_dir = "dist"
        runtime = forge.OnHosted {protection = forge.Protection {modes = ["org_members", "org_members"]}}
    }]
})
