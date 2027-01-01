"""
Negative test — a Protection.exempt_paths entry that is not a path.
"""

# expect: each entry is a path prefix starting with /

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "fixture"
    control_plane = forge.ControlPlane {}
    frontends = [forge.Frontend {
        name = "site", image = "ghcr.io/acme/site", path = "site", type = "vite", public_dir = "dist"
        runtime = forge.OnHosted {protection = forge.Protection {exempt_paths = ["webhooks"]}}
    }]
})
