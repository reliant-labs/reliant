"""
Negative test — the masked base refreshes at least weekly.
"""

# expect: refreshEvery 200h must be whole hours from 1h to 168h

import forge

output = forge.render(forge.Bundle {
    project = "shop"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    databases = [forge.ManagedDatabase {name = "shop", runtime = forge.OnHosted {}, spec = {branching = {allow = [{environments = ["staging"]}], masking = {}, refreshEvery = "200h"}}}]
})
