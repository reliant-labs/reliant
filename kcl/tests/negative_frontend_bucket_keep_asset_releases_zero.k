"""
Negative test — OnBucket.keep_asset_releases = 0 serves no release at all.
"""

# expect: OnBucket.keep_asset_releases must be at least 1

import forge

output = forge.render(forge.Bundle {
    project = "fixture"
    frontends = [forge.Frontend {name = "web", type = "vite", path = "web", runtime = forge.OnBucket {bucket = "gs://acme-web", keep_asset_releases = 0}}]
})
