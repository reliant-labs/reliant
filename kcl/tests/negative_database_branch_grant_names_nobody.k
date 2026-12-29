"""
Negative test — a grant names an env, a preview template, or both.
"""

# expect: names no env and no preview template

import forge

output = forge.render(forge.Bundle {
    project = "shop"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    databases = [forge.ManagedDatabase {name = "shop", runtime = forge.OnHosted {}, spec = {branching = {allow = [{forms = ["schema"]}]}}}]
})
