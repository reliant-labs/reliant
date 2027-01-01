"""
Negative test — a point in time recovers a full branch only: a masked branch
is the source's masked base as of its last refresh.
"""

# expect: pointInTime applies to form full only

import forge

output = forge.render(forge.Bundle {
    project = "shop"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    databases = [forge.ManagedDatabase {name = "shop", runtime = forge.OnHosted {}, spec = {branchFrom = {environment = "prod", pointInTime = "2026-12-01T00:00:00Z"}}}]
})
