"""
Negative test — server describes a cluster you run; a hosted database refuses it.
"""

# expect: `server` describes a cluster you run

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    databases = [forge.ManagedDatabase {
        name = "orders"
        runtime = forge.OnHosted {}
        server = forge.DatabaseServer {spread = True}
    }]
})
