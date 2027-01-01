"""
Negative test — "/" in Protection.exempt_paths exempts every path: that is a
public binding, which is spelled modes = [].
"""

# expect: never / itself

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "fixture"
    control_plane = forge.ControlPlane {}
    frontends = [forge.Frontend {
        name = "site", image = "ghcr.io/acme/site", path = "site", type = "vite", public_dir = "dist"
        runtime = forge.OnHosted {protection = forge.Protection {exempt_paths = ["/"]}}
    }]
})
