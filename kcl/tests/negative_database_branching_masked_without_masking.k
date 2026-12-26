"""
Negative test — offering a masked branch needs a masking policy (even an
empty one, which masks every unclassified text column).
"""

# expect: offers masked but declares no masking

import forge

output = forge.render(forge.Bundle {
    project = "shop"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    databases = [forge.ManagedDatabase {name = "shop", runtime = forge.OnHosted {}, spec = {branching = {allow = [{environments = ["staging"]}]}}}]
})
