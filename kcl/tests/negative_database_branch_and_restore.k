"""
Negative test — a database bootstraps once: from a backup of this env
(restore) or from a branch of another env (branchFrom), never both.
"""

# expect: at most one of the fields in [restore branchFrom]

import forge

output = forge.render(forge.Bundle {
    project = "shop"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    databases = [forge.ManagedDatabase {name = "shop", runtime = forge.OnHosted {}, spec = {
        restore = {sourceDatabase = "shop"}
        branchFrom = {environment = "prod"}
    }}]
})
