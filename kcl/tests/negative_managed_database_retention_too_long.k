"""
Negative test — ManagedDatabase spec: backup = {retentionDays = 36}. Refused at author time, as Go's
ManagedDatabaseSpec.Validate refuses it.
"""

# expect: DatabaseBackup.retentionDays must be at most 35

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    databases = [forge.ManagedDatabase {
        name = "orders"
        runtime = forge.OnHosted {}
        spec = {backup = {retentionDays = 36}}
    }]
})
