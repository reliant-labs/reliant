"""
Negative test — the refresh interval is whole hours, at least one.
"""

# expect: DatabaseBranching.refreshEvery must match

import forge

output = forge.render(forge.Bundle {
    project = "shop"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    databases = [forge.ManagedDatabase {name = "shop", runtime = forge.OnHosted {}, spec = {branching = {allow = [{environments = ["staging"]}], masking = {}, refreshEvery = "30m"}}}]
})
