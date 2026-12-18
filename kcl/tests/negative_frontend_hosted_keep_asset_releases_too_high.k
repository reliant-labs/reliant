"""
Negative test — OnHosted.keep_asset_releases above 16, further back than the
platform's origin looks for a missing asset.
"""

# expect: OnHosted.keep_asset_releases must be between 2 and 16

import forge

output = forge.render(forge.Bundle {
    project = "fixture"
    control_plane = forge.ControlPlane {}
    frontends = [forge.Frontend {name = "web", type = "vite", path = "web", image = "ghcr.io/acme/web", runtime = forge.OnHosted {keep_asset_releases = 17}}]
})
