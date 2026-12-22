"""
Negative test — a Protection `password` while modes leaves "password" out: the
secret would be read for a mode the gate never offers.
"""

# expect: Protection.password is required exactly when modes includes "password"

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "fixture"
    control_plane = forge.ControlPlane {}
    frontends = [forge.Frontend {
        name = "site", image = "ghcr.io/acme/site", path = "site", type = "vite", public_dir = "dist"
        runtime = forge.OnHosted {protection = forge.Protection {password = forge.ManagedSecret {name = "SITE_PASSWORD"}}}
    }]
})
