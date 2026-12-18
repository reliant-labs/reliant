"""
Negative test — OnBucket.keep_asset_releases above keep_releases.

The carried assets are read from the archived releases; retention would have
deleted the older ones before they could be carried.
"""

# expect: OnBucket.keep_asset_releases (5) must be at most keep_releases (3)

import forge

output = forge.render(forge.Bundle {
    project = "fixture"
    frontends = [forge.Frontend {name = "web", type = "vite", path = "web", runtime = forge.OnBucket {bucket = "gs://acme-web", keep_releases = 3, keep_asset_releases = 5}}]
})
