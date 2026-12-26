"""
Negative test — owner and roles are for a cluster you run.
"""

# expect: `owner` and `roles` are for a cluster you run

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    databases = [forge.ManagedDatabase {
        name = "orders"
        runtime = forge.OnHosted {}
        owner = forge.DatabaseOwner {role = "shop"}
    }]
})
