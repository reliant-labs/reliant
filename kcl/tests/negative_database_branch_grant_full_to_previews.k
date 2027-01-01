"""
Negative test — a source never grants an unmasked branch to previews.
"""

# expect: full (unmasked) cannot be granted to previews

import forge

output = forge.render(forge.Bundle {
    project = "shop"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    databases = [forge.ManagedDatabase {name = "shop", runtime = forge.OnHosted {}, spec = {branching = {allow = [{previewsOf = ["preview"], forms = ["full"]}]}}}]
})
