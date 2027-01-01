"""
Negative test — an optional Protection password: a gate whose password may be
absent admits nobody, or everybody.
"""

# expect: Protection.password cannot be optional

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "fixture"
    control_plane = forge.ControlPlane {}
    frontends = [forge.Frontend {
        name = "site", image = "ghcr.io/acme/site", path = "site", type = "vite", public_dir = "dist"
        runtime = forge.OnHosted {protection = forge.Protection {
            modes = ["password"]
            password = forge.ManagedSecret {name = "SITE_PASSWORD", optional = True}
        }}
    }]
})
