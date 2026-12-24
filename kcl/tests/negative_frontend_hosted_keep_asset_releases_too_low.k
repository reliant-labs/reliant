"""
Negative test — OnHosted.keep_asset_releases = 1 is refused, not clamped.

Keeping only the release going live deletes the chunks every tab opened
before the deploy lazy-loads next.
"""

# expect: OnHosted.keep_asset_releases must be between 2 and 16

import forge

output = forge.render(forge.Bundle {
    project = "fixture"
    control_plane = forge.ControlPlane {}
    frontends = [forge.Frontend {name = "web", type = "vite", path = "web", image = "ghcr.io/acme/web", runtime = forge.OnHosted {keep_asset_releases = 1}}]
})
