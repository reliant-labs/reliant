"""
Negative test — backups names a store for a cluster you run; a hosted database refuses it.
"""

# expect: `backups` names a store for a cluster you run

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    databases = [forge.ManagedDatabase {
        name = "orders"
        runtime = forge.OnHosted {}
        backups = forge.DatabaseBackups {destination = "gs://acme/prod"}
    }]
})
