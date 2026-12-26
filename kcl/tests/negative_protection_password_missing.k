"""
Negative test — "password" in Protection.modes with no `password`: the gate
would have no value to check.
"""

# expect: Protection.password is required exactly when modes includes "password"

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "fixture"
    control_plane = forge.ControlPlane {}
    frontends = [forge.Frontend {
        name = "site", image = "ghcr.io/acme/site", path = "site", type = "vite", public_dir = "dist"
        runtime = forge.OnHosted {protection = forge.Protection {modes = ["org_members", "password"]}}
    }]
})
